// Package api menyediakan HTTP handlers dan router untuk KPI SQL AI backend.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"kpi-sql-ai/backend/internal/catalog"
	"kpi-sql-ai/backend/internal/executor"
	"kpi-sql-ai/backend/internal/guard"
	"kpi-sql-ai/backend/internal/llm"
	"kpi-sql-ai/backend/internal/planner"
	"kpi-sql-ai/backend/internal/renderer"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

// RouterConfig holds configuration for the API router.
type RouterConfig struct {
	DBDSN string // PostgreSQL DSN untuk executor & audit log
}

// requestTimeout mengembalikan batas waktu HTTP: timeout LLM + margin.
func requestTimeout() time.Duration {
	llmTimeout := 180 * time.Second
	if v := os.Getenv("LLM_TIMEOUT"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			llmTimeout = d
		}
	}
	return llmTimeout + 30*time.Second
}

// writeJSON menulis respons JSON dengan status code yang benar.
//
// Sebelumnya SEMUA respons — termasuk error — keluar sebagai HTTP 200, jadi
// frontend tidak bisa membedakan sukses dari gagal tanpa mengintip isi body.
func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		log.Printf("[api] encode response: %v", err)
	}
}

// writeError menulis error terstruktur memakai kode dari docs/CONTRACTS.md §5.
func writeError(w http.ResponseWriter, status int, code, message, traceID string) {
	writeJSON(w, status, map[string]any{
		"error":    code,
		"message":  message,
		"trace_id": traceID,
	})
}

// auditAsync mencatat request ke ai_query_log tanpa memblokir respons.
//
// Guardrail #10: SETIAP request dicatat, bukan hanya yang dapat feedback —
// log inilah bahan mentah untuk memperbaiki katalog nanti.
func auditAsync(dbDSN string, entry executor.LogEntry) {
	if dbDSN == "" {
		return
	}
	go func() {
		if err := executor.SaveFromDSN(dbDSN, entry); err != nil {
			log.Printf("[audit] gagal menyimpan trace_id=%s: %v", entry.TraceID, err)
		}
	}()
}

// NewRouter builds and returns the chi router with all routes configured.
func NewRouter(cat *catalog.Catalog, llmClient llm.Client) http.Handler {
	return NewRouterWithDB(cat, llmClient, "")
}

// NewRouterWithDB builds router dengan koneksi database untuk executor & audit log.
func NewRouterWithDB(cat *catalog.Catalog, llmClient llm.Client, dbDSN string) http.Handler {
	return NewRouterFull(cat, llmClient, dbDSN, "", "")
}

// NewRouterFull builds router dengan semua konfigurasi termasuk embedding cache path.
func NewRouterFull(cat *catalog.Catalog, llmClient llm.Client, dbDSN, appDSN, embedCachePath string) http.Handler {
	r := chi.NewRouter()

	// Middleware.
	r.Use(middleware.RequestID)
	r.Use(middleware.RealIP)
	r.Use(middleware.Logger)
	r.Use(middleware.Recoverer)
	// 65 * 1000 tanpa satuan = 65 mikrodetik, bukan 65 detik — setiap request
	// mati sebelum sempat berjalan. Satuan wajib eksplisit.
	//
	// Timeout HTTP harus lebih longgar daripada timeout LLM, kalau tidak
	// request dipotong di sini sebelum model sempat menjawab dan errornya
	// menyesatkan ("context canceled" alih-alih "LLM lambat").
	r.Use(middleware.Timeout(requestTimeout()))

	// Planner dibuat SEKALI, bukan per request — konstruksinya membangun index
	// retriever dan memuat cache embedding, yang mahal kalau diulang tiap kali.
	pl := planner.NewWithCache(cat, llmClient, embedCachePath)

	// Health check — M0 gate.
	r.Get("/healthz", healthHandler(cat))

	// API v1 routes.
	r.Route("/api/v1", func(r chi.Router) {
		// askHandler & feedbackHandler cuma MENULIS audit -> DB aplikasi.
		// executeHandler MEMBACA KPI -> DB client. Jangan ditukar.
		r.Post("/ask", askHandler(cat, pl, appDSN))
		// /ask/stream memakai planner dan guard yang SAMA; bedanya cuma bentuk
		// respons. /ask dipertahankan karena eval harness bergantung padanya.
		r.Post("/ask/stream", askStreamHandler(cat, pl, appDSN))
		r.Post("/render", renderHandler(cat))
		r.Post("/execute", executeHandler(cat, dbDSN))
		r.Get("/catalog", catalogHandler(cat))
		r.Post("/feedback", feedbackHandler(appDSN))
	})

	return r
}

// healthHandler returns 200 OK if the server is running.
func healthHandler(cat *catalog.Catalog) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{
			"status":    "ok",
			"metrics":   fmt.Sprintf("%d", len(cat.Metrics)),
			"dimensions": fmt.Sprintf("%d", len(cat.Dimensions)),
			"filters":   fmt.Sprintf("%d", len(cat.Filters)),
		})
	}
}

// askHandler handles POST /api/v1/ask — NL question → QueryIntent + SQL.
func askHandler(cat *catalog.Catalog, pl *planner.Planner, dbDSN string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Question string `json:"question"`
			// PriorIntent membuat pertanyaan lanjutan ("sama tapi weekly")
			// bisa dijawab. Frontend mengirim balik intent yang sedang tampil.
			PriorIntent *planner.QueryIntent `json:"prior_intent,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_REQUEST", err.Error(), "")
			return
		}
		defer r.Body.Close()

		if strings.TrimSpace(req.Question) == "" {
			writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "question tidak boleh kosong", "")
			return
		}

		log.Printf("[ask] question: %s", req.Question)

		traceID := generateTraceID()
		startTime := time.Now()

		audit := func(sql, clarification, errMsg string, intent any) {
			intentJSON, _ := json.Marshal(intent)
			auditAsync(dbDSN, executor.LogEntry{
				TraceID:       traceID,
				Question:      req.Question,
				IntentJSON:    string(intentJSON),
				SQL:           sql,
				DurationMS:    time.Since(startTime).Milliseconds(),
				Error:         errMsg,
				Clarification: clarification,
			})
		}

		// Step 1-2: Planner — retrieve + LLM → QueryIntent.
		intent, trace, err := pl.PlanWithTrace(r.Context(), req.Question, req.PriorIntent)
		if err != nil {
			log.Printf("[ask] planner error: %v", err)
			audit("", "", err.Error(), nil)
			writeError(w, http.StatusServiceUnavailable, "LLM_UNAVAILABLE", err.Error(), traceID)
			return
		}

		// Step 3-6: guard + render + validasi, satu jalur dengan /ask/stream.
		out := finalizeAsk(req.Question, intent, cat)

		// Klarifikasi bukan error (P5) — dikembalikan sebagai 200.
		if out.Clarification != "" {
			audit("", out.Clarification, "", intent)
			writeJSON(w, http.StatusOK, map[string]any{
				"clarification_needed": out.Clarification,
				"unmapped":             intent.Unmapped,
				"suggestions":          out.Suggestions,
			"chart_hint":           out.ChartHint,
				"trace":                trace,
				"trace_id":             traceID,
				"duration_ms":          time.Since(startTime).Milliseconds(),
			})
			return
		}

		if out.ErrCode != "" {
			audit(out.SQL, "", out.ErrMessage, intent)
			writeError(w, out.HTTPStatus, out.ErrCode, out.ErrMessage, traceID)
			return
		}

		audit(out.SQL, "", "", intent)

		writeJSON(w, http.StatusOK, map[string]any{
			"intent":       intent,
			"sql":          out.SQL,
			"sql_display":  out.SQLDisplay,
			"args_preview": out.Args,
			"warnings":     out.Warnings,
			"candidates":   intent.Candidates,
			"chart_hint":   out.ChartHint,
			"trace":        trace,
			"trace_id":     traceID,
			"duration_ms":  time.Since(startTime).Milliseconds(),
		})
	}
}

// sseEvent adalah satu frame yang akan ditulis ke klien.
type sseEvent struct {
	Name string
	Data any
}

// askStreamHandler handles POST /api/v1/ask/stream — sama dengan /ask, tapi
// mengalirkan kemajuan lewat SSE selagi planner bekerja.
//
// KENAPA ADA: generasi memakan ~60 detik pada qwen3.6-35b-a3b, dan 96% token
// yang keluar di rentang itu adalah reasoning (terukur: 2626 dari 2740). Di
// /ask semua itu tak terlihat — user cuma melihat spinner. Di sini penalaran
// model mengalir ke layar begitu diproduksi.
//
// Yang DIALIRKAN cuma penalaran. Intent dan SQL tetap dikirim sekali, utuh,
// setelah semua guard lewat — P4 (SQL yang tampil selalu SQL yang dijalankan)
// tidak boleh dikompromikan demi animasi.
func askStreamHandler(cat *catalog.Catalog, pl *planner.Planner, dbDSN string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Question    string               `json:"question"`
			PriorIntent *planner.QueryIntent `json:"prior_intent,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_REQUEST", err.Error(), "")
			return
		}
		defer r.Body.Close()

		if strings.TrimSpace(req.Question) == "" {
			writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "question tidak boleh kosong", "")
			return
		}

		flusher, ok := w.(http.Flusher)
		if !ok {
			writeError(w, http.StatusInternalServerError, "SSE_UNSUPPORTED",
				"streaming tidak didukung di server ini", "")
			return
		}

		log.Printf("[ask/stream] question: %s", req.Question)

		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		// Proxy yang menyangga respons akan menahan seluruh aliran sampai
		// selesai — persis membatalkan gunanya streaming. Header ini yang
		// mematikannya di nginx dan sejenisnya.
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)
		flusher.Flush()

		traceID := generateTraceID()
		startTime := time.Now()
		ctx := r.Context()

		events := make(chan sseEvent, 64)

		go func() {
			defer close(events)

			// Kirim langsung tanpa memilih ctx.Done().
			//
			// Versi sebelumnya membatalkan pengiriman begitu ctx selesai. Itu
			// SALAH untuk deadline server: saat middleware.Timeout habis
			// (LLM_TIMEOUT + 30s), klien MASIH tersambung dan menunggu, tapi
			// event terakhir tidak pernah terkirim — stream tertutup tanpa
			// `done` maupun `error`, dan spinner di UI berputar selamanya.
			//
			// Aman dari deadlock: loop penulis di bawah membaca sampai channel
			// ini ditutup, dan penutupnya adalah defer di goroutine ini.
			send := func(name string, data any) {
				events <- sseEvent{Name: name, Data: data}
			}

			audit := func(sql, clarification, errMsg string, intent any) {
				intentJSON, _ := json.Marshal(intent)
				auditAsync(dbDSN, executor.LogEntry{
					TraceID:       traceID,
					Question:      req.Question,
					IntentJSON:    string(intentJSON),
					SQL:           sql,
					DurationMS:    time.Since(startTime).Milliseconds(),
					Error:         errMsg,
					Clarification: clarification,
				})
			}

			intent, trace, err := pl.PlanStream(ctx, req.Question, req.PriorIntent, func(e planner.Event) {
				switch e.Kind {
				case planner.EventThinking:
					send("thinking", map[string]any{"delta": e.Delta})
				case planner.EventPhase:
					payload := map[string]any{"phase": string(e.Phase)}
					if e.Phase == planner.PhaseCandidates {
						payload["metrics"] = e.MetricCount
					}
					send("phase", payload)
				}
			})
			if err != nil {
				// Dua sebab yang tampak sama lewat ctx.Err() tapi menuntut
				// perlakuan berlawanan — menyamakannya adalah bug yang bikin
				// spinner menggantung:
				//
				//   Canceled         klien memutus koneksi (tombol Stop). Tidak
				//                    ada lagi yang membaca; diam saja.
				//   DeadlineExceeded batas waktu SERVER habis. Klien masih di
				//                    sana dan menunggu — WAJIB diberi tahu.
				switch {
				case errors.Is(ctx.Err(), context.Canceled):
					log.Printf("[ask/stream] dibatalkan klien trace_id=%s", traceID)
					return

				case errors.Is(ctx.Err(), context.DeadlineExceeded):
					log.Printf("[ask/stream] deadline server terlampaui trace_id=%s", traceID)
					audit("", "", "deadline terlampaui", nil)
					send("error", map[string]any{
						"error": "TIMEOUT",
						"message": fmt.Sprintf(
							"Model belum selesai setelah %s. Coba persempit pertanyaannya, "+
								"atau naikkan LLM_TIMEOUT.", requestTimeout()),
						"trace_id": traceID,
					})
					return
				}

				log.Printf("[ask/stream] planner error: %v", err)
				audit("", "", err.Error(), nil)
				send("error", map[string]any{
					"error": "LLM_UNAVAILABLE", "message": err.Error(), "trace_id": traceID,
				})
				return
			}

			send("phase", map[string]any{"phase": "rendering"})

			out := finalizeAsk(req.Question, intent, cat)

			switch {
			case out.Clarification != "":
				audit("", out.Clarification, "", intent)
				send("clarification", map[string]any{
					"clarification_needed": out.Clarification,
					"unmapped":             intent.Unmapped,
					"suggestions":          out.Suggestions,
			"chart_hint":           out.ChartHint,
				})
			case out.ErrCode != "":
				audit(out.SQL, "", out.ErrMessage, intent)
				send("error", map[string]any{
					"error": out.ErrCode, "message": out.ErrMessage, "trace_id": traceID,
				})
				return
			default:
				audit(out.SQL, "", "", intent)
				send("intent", intent)
				send("sql", map[string]any{
					"sql":          out.SQL,
					"sql_display":  out.SQLDisplay,
					"args_preview": out.Args,
					"warnings":     out.Warnings,
					"candidates":   intent.Candidates,
					"chart_hint":   out.ChartHint,
				})
			}

			send("done", map[string]any{
				"trace":       trace,
				"trace_id":    traceID,
				"duration_ms": time.Since(startTime).Milliseconds(),
			})
		}()

		// Satu-satunya penulis ke ResponseWriter ada di loop ini — http.ResponseWriter
		// tidak aman dipakai dari banyak goroutine.
		ping := time.NewTicker(15 * time.Second)
		defer ping.Stop()

		for {
			select {
			case ev, open := <-events:
				if !open {
					log.Printf("[ask/stream] selesai trace_id=%s durasi=%dms",
						traceID, time.Since(startTime).Milliseconds())
					return
				}
				data, err := json.Marshal(ev.Data)
				if err != nil {
					log.Printf("[ask/stream] marshal event %s: %v", ev.Name, err)
					continue
				}
				fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Name, data)
				flusher.Flush()
				ping.Reset(15 * time.Second)

			case <-ping.C:
				// Komentar SSE: menjaga koneksi hidup selama fase retrieval,
				// yang bisa lama dan tidak menghasilkan event apa pun.
				fmt.Fprint(w, ": ping\n\n")
				flusher.Flush()
			}
			// SENGAJA TIDAK ada `case <-ctx.Done()`. Keluar di situ berarti
			// menutup stream tanpa frame penutup tepat pada saat klien paling
			// butuh penjelasan (deadline server). Loop ini hanya berhenti kalau
			// producer menutup channel — dan producer selalu menutupnya lewat
			// defer, termasuk di jalur error.
			//
			// Kalau klien benar-benar sudah pergi, penulisan ke socket mati
			// gagal di level TCP dan producer ikut berhenti karena ctx-nya
			// dibatalkan. Tidak ada yang menggantung.
		}
	}
}

// askOutcome adalah hasil pipeline pasca-planner: guard, render, validasi SQL,
// dan validasi rentang tanggal.
//
// Diekstrak supaya /ask dan /ask/stream memakai SATU jalur keputusan. Dua
// handler yang masing-masing menyalin urutan guard adalah cara paling pasti
// untuk membuat versi streaming diam-diam lebih longgar daripada versi biasa.
type askOutcome struct {
	// Clarification terisi kalau user perlu ditanya balik (P5) — ini BUKAN error.
	Clarification string
	Suggestions   []string

	// ErrCode terisi kalau request harus ditolak. HTTPStatus menyertainya.
	ErrCode    string
	ErrMessage string
	HTTPStatus int

	SQL        string
	SQLDisplay string
	Args       []any
	Warnings   []string
	ChartHint  bool
}

// finalize menjalankan guard + render + validasi atas intent hasil planner.
//
// intent DIUBAH DI TEMPAT oleh guard.InjectSafety — batas pengaman yang
// disuntikkan harus ikut terlihat di intent yang dikirim balik ke klien,
// karena klien memakainya untuk /execute.
func finalizeAsk(question string, intent *planner.QueryIntent, cat *catalog.Catalog) askOutcome {
	// Ditegakkan di BATAS KELUARAN, bukan cuma di planner: intent inilah yang
	// dikirim ke klien, dan klien memperlakukan setiap field array sebagai
	// array. Slice nil akan sampai ke sana sebagai `null` dan mematikan UI.
	//
	// renderer.Render juga menormalkan, tapi ia menerima intent BY VALUE —
	// pembersihannya tidak pernah terlihat oleh intent yang kita kirim balik.
	planner.NormalizeIntent(intent)

	chartHint := planner.DetectChartRequest(question)

	if intent.ClarificationNeeded != "" {
		return askOutcome{
			Clarification: intent.ClarificationNeeded,
			Suggestions:   intent.Suggestions,
			ChartHint:     chartHint,
		}
	}

	// Guard #6/#7: terapkan batas pengaman dan tampilkan ke user.
	safeIntent, safetyWarnings := guard.InjectSafety(*intent, cat)
	*intent = safeIntent

	// Teknologi yang diminta tapi tidak terwakili metric mana pun.
	//
	// Ditaruh di DEPAN daftar warning: kalau user minta 2G/4G/5G dan hanya
	// dapat 4G, itu hal pertama yang perlu dia tahu — bukan catatan keempat di
	// bawah peringatan LIMIT.
	techWarnings := planner.DetectTechGaps(question, *intent, cat)

	// Filter yang disebut user tapi tidak terpasang. Ditaruh PALING DEPAN:
	// akibatnya paling besar (hasil mencakup seluruh jaringan) dan paling
	// tidak kelihatan (tidak ada error, angkanya wajar).
	if w := planner.DetectFilterHilang(question, *intent); w != "" {
		techWarnings = append([]string{w}, techWarnings...)
	}

	sql, sqlDisplay, args, warnings, err := renderer.Render(*intent, cat)
	warnings = append(append(techWarnings, safetyWarnings...), warnings...)
	if err != nil {
		// Varian yang memang tidak punya tabel (busy hour 2G) BUKAN kegagalan
		// teknis — itu pertanyaan yang tidak bisa dijawab, dan user berhak tahu
		// alasannya. Pesan mentahnya menyebut nama tabel internal
		// ("meas_2g_daily"), yang tidak berarti apa-apa bagi orang yang
		// bertanya soal busy hour.
		if errors.Is(err, renderer.ErrVariantTidakTersedia) {
			return askOutcome{
				Clarification: pesanVarianTidakTersedia(intent.TableVariant),
				Suggestions:   intent.Candidates,
				ChartHint:     chartHint,
			}
		}
		// Gagal render diperlakukan sebagai klarifikasi, bukan error — sama
		// seperti di /ask sebelum streaming ada.
		return askOutcome{
			Clarification: err.Error(),
			Suggestions:   cat.AllMetricIDs()[:min(5, len(cat.AllMetricIDs()))],
			ChartHint:     chartHint,
		}
	}

	if err := guard.ValidateSQL(sql); err != nil {
		return askOutcome{
			ErrCode: "GUARD_REJECTED", ErrMessage: err.Error(),
			HTTPStatus: http.StatusBadRequest,
		}
	}

	if err := guard.ValidateDateRange(intent.DateFrom, intent.DateTo, intent.TimeGrain, intent.TableVariant, cat); err != nil {
		return askOutcome{
			ErrCode: "DATE_RANGE_TOO_WIDE", ErrMessage: err.Error(),
			HTTPStatus: http.StatusBadRequest,
		}
	}

	return askOutcome{SQL: sql, SQLDisplay: sqlDisplay, Args: args, Warnings: warnings, ChartHint: chartHint}
}

// pesanVarianTidakTersedia menerjemahkan renderer.ErrVariantTidakTersedia jadi
// kalimat yang berguna untuk user.
//
// Selalu menawarkan JALAN KELUAR, bukan cuma menyatakan penolakan: user yang
// diberi tahu "tidak tersedia" tanpa alternatif akan menebak-nebak ulang
// pertanyaannya, dan tebakan berikutnya biasanya lebih buruk.
//
// JANGAN diubah jadi diam-diam memakai meas_2g_daily_bh_traffic untuk 2G.
// Basisnya beda (Erlang traffic, bukan active user) sehingga angkanya tidak
// sebanding dengan 4G/5G — keputusan user 2026-08-04.
func pesanVarianTidakTersedia(variant string) string {
	switch variant {
	case "bh_activeuser":
		return "Busy hour hanya tersedia untuk 4G dan 5G, tidak untuk 2G. " +
			"Mau dilanjutkan dengan data harian 2G, atau busy hour untuk 4G/5G?"
	case "hourly":
		return "Data per jam tidak tersedia untuk teknologi itu. " +
			"Mau dilanjutkan dengan data harian?"
	default:
		return "Varian data yang diminta tidak tersedia untuk teknologi itu. " +
			"Mau dilanjutkan dengan data harian?"
	}
}

// renderHandler handles POST /api/v1/render — intent → SQL (deterministik).
func renderHandler(cat *catalog.Catalog) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Intent planner.QueryIntent `json:"intent"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, `{"error":"invalid request body"}`, http.StatusBadRequest)
			return
		}
		defer r.Body.Close()

		sql, sqlDisplay, args, warnings, err := renderer.Render(req.Intent, cat)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_INTENT", err.Error(), "")
			return
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"sql":          sql,
			"sql_display":  sqlDisplay,
			"args_preview": args,
			"warnings":     warnings,
		})
	}
}

// executeHandler handles POST /api/v1/execute — run query and stream results via SSE.
func executeHandler(cat *catalog.Catalog, dbDSN string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Intent planner.QueryIntent `json:"intent"`
			Format string              `json:"format"` // json | csv
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, `{"error":"invalid request body"}`, http.StatusBadRequest)
			return
		}
		defer r.Body.Close()

		log.Printf("[execute] intent: %+v", req.Intent)

		traceID := generateTraceID()
		startTime := time.Now()

		// Step 1-2: Renderer (validasi allowlist ada di dalamnya).
		sql, _, args, _, err := renderer.Render(req.Intent, cat)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_INTENT", err.Error(), traceID)
			return
		}

		// Step 3: Guard — validate SQL safety (parse + multi-statement).
		if err := guard.ValidateSQL(sql); err != nil {
			writeError(w, http.StatusBadRequest, "GUARD_REJECTED", err.Error(), traceID)
			return
		}

		// Step 4: Validate date range (hard guardrail).
		if err := guard.ValidateDateRange(req.Intent.DateFrom, req.Intent.DateTo, req.Intent.TimeGrain, req.Intent.TableVariant, cat); err != nil {
			writeError(w, http.StatusBadRequest, "DATE_RANGE_TOO_WIDE", err.Error(), traceID)
			return
		}

		if dbDSN == "" {
			writeError(w, http.StatusServiceUnavailable, "DATABASE_NOT_CONFIGURED",
				"DATABASE_DSN belum diset — eksekusi query tidak tersedia", traceID)
			return
		}

		// Step 5: Connect to database.
		exec, err := executor.NewFromDSN(cat, dbDSN)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "DATABASE_CONNECTION_FAILED", err.Error(), traceID)
			return
		}
		defer exec.Close()

		intentJSON, _ := json.Marshal(req.Intent)
		auditAsync(dbDSN, executor.LogEntry{
			TraceID:    traceID,
			IntentJSON: string(intentJSON),
			SQL:        sql,
		})

		// Step 6: Handle format.
		switch req.Format {
		case "csv":
			handleCSVExport(w, r, exec, sql, args, traceID)
		default:
			handleSSEStreaming(w, r, exec, sql, args, traceID, startTime)
		}
	}
}

// handleSSEStreaming sends query results via Server-Sent Events.
func handleSSEStreaming(w http.ResponseWriter, r *http.Request, exec *executor.Executor, sql string, args []any, traceID string, startTime time.Time) {
	// Set SSE headers.
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("Access-Control-Allow-Origin", "*")

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "SSE not supported", http.StatusInternalServerError)
		return
	}

	eventCh := make(chan executor.StreamEvent, 10)

	ctx := r.Context()
	go func() {
		if err := exec.RunWithSSE(ctx, sql, args, eventCh); err != nil {
			log.Printf("[execute] SSE error: %v", err)
		}
	}()

	// Stream events.
	for event := range eventCh {
		data, _ := json.Marshal(event.Payload)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event.Type, data)
		flusher.Flush()
	}

	durationMS := time.Since(startTime).Milliseconds()
	log.Printf("[execute] SSE done trace_id=%s duration=%dms", traceID, durationMS)
}

// handleCSVExport executes query and writes results to CSV.
//
// Path "/tmp" di-hardcode sebelumnya — tidak ada di Windows (mesin dev), dan
// file-nya tidak pernah dihapus sehingga menumpuk. Sekarang pakai temp dir OS
// dan dibersihkan setelah dikirim.
func handleCSVExport(w http.ResponseWriter, r *http.Request, exec *executor.Executor, sql string, args []any, traceID string) {
	tmpFile, err := os.CreateTemp("", "kpi-export-*.csv")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "EXPORT_FAILED", err.Error(), traceID)
		return
	}
	tmpPath := tmpFile.Name()
	tmpFile.Close()
	defer os.Remove(tmpPath)

	rowCount, err := exec.ExportCSV(r.Context(), sql, args, tmpPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "EXPORT_FAILED", err.Error(), traceID)
		return
	}

	w.Header().Set("Content-Type", "text/csv")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="kpi-export-%s.csv"`, traceID))
	http.ServeFile(w, r, tmpPath)

	log.Printf("[execute] CSV exported trace_id=%s rows=%d", traceID, rowCount)
}

// catalogHandler handles GET /api/v1/catalog — return catalog for autocomplete.
func catalogHandler(cat *catalog.Catalog) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"metrics":    cat.Metrics,
			"dimensions": cat.Dimensions,
			"filters":    cat.Filters,
			"tables":     cat.Tables,
		})
	}
}

// feedbackHandler handles POST /api/v1/feedback — user feedback on query results.
func feedbackHandler(dbDSN string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			TraceID       string `json:"trace_id"`
			Rating        string `json:"rating"` // up | down
			Comment       string `json:"comment"`
			User          string `json:"user"`
			Question      string `json:"question"`
			IntentJSON    string `json:"intent_json"`
			SQL           string `json:"sql"`
			DurationMS    int64  `json:"duration_ms"`
			RowCount      int    `json:"row_count"`
			Error         string `json:"error"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, `{"error":"invalid request body"}`, http.StatusBadRequest)
			return
		}
		defer r.Body.Close()

		log.Printf("[feedback] trace_id=%s rating=%s", req.TraceID, req.Rating)

		if dbDSN == "" {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]string{
				"status":  "ok",
				"message": "Feedback diterima (database belum dikonfigurasi)",
			})
			return
		}

		// Save to ai_query_log table.
		entry := executor.LogEntry{
			TraceID:    req.TraceID,
			Question:   req.Question,
			IntentJSON: req.IntentJSON,
			SQL:        req.SQL,
			DurationMS: req.DurationMS,
			RowCount:   req.RowCount,
			Error:      req.Error,
			User:       req.User,
			Feedback:   fmt.Sprintf("%s: %s", req.Rating, req.Comment),
		}

		if err := executor.SaveFromDSN(dbDSN, entry); err != nil {
			log.Printf("[feedback] save error: %v", err)
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]string{
				"status":  "error",
				"message": "Gagal menyimpan feedback ke database",
			})
			return
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{
			"status":  "ok",
			"message": "Feedback disimpan",
		})
	}
}

// generateTraceID creates a unique trace ID using timestamp.
func generateTraceID() string {
	return fmt.Sprintf("trace-%d", time.Now().UnixNano())
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
