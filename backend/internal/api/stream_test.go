package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"kpi-sql-ai/backend/internal/llm"
)

// sseFrame adalah satu frame hasil parsing respons text/event-stream.
type sseFrame struct {
	Event string
	Data  map[string]any
}

// parseSSE memecah body SSE menjadi daftar frame.
//
// Komentar keep-alive (baris diawali ":") sengaja dibuang di sini — itu bukan
// event, dan klien pun mengabaikannya.
func parseSSE(t *testing.T, body string) []sseFrame {
	t.Helper()

	var frames []sseFrame
	for _, raw := range strings.Split(body, "\n\n") {
		var name string
		var dataLines []string

		for _, line := range strings.Split(raw, "\n") {
			switch {
			case strings.HasPrefix(line, "event:"):
				name = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			case strings.HasPrefix(line, "data:"):
				dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
			}
		}
		if len(dataLines) == 0 {
			continue
		}

		joined := strings.Join(dataLines, "\n")
		var data map[string]any
		if err := json.Unmarshal([]byte(joined), &data); err != nil {
			// Event `intent` berisi objek; kalau ada yang bukan objek, itu
			// pelanggaran kontrak dan layak menggagalkan test.
			t.Fatalf("data event %q bukan objek JSON: %v\nraw: %s", name, err, joined)
		}
		frames = append(frames, sseFrame{Event: name, Data: data})
	}
	return frames
}

func askStream(t *testing.T, h http.Handler, body string) (int, string, []sseFrame) {
	t.Helper()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/ask/stream", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	return rec.Code, rec.Header().Get("Content-Type"), parseSSE(t, rec.Body.String())
}

func eventsNamed(frames []sseFrame, name string) []sseFrame {
	var out []sseFrame
	for _, f := range frames {
		if f.Event == name {
			out = append(out, f)
		}
	}
	return out
}

// TestAskStreamEmitsThinkingBeforeSQL mengunci alasan endpoint ini ada:
// penalaran model harus sampai ke klien SEBELUM jawaban selesai disusun.
//
// Kalau `thinking` muncul setelah `sql`, streaming-nya tidak ada gunanya —
// user tetap menatap layar kosong sepanjang generasi.
func TestAskStreamEmitsThinkingBeforeSQL(t *testing.T) {
	cat := loadCatalog(t)
	fake := &fakeLLM{content: priorIntentJSON}
	h := NewRouterFull(cat, fake, "", "", "")

	code, contentType, frames := askStream(t, h, `{
		"question": "sama tapi weekly",
		"prior_intent": `+priorIntentJSON+`
	}`)

	if code != http.StatusOK {
		t.Fatalf("status = %d, mau 200", code)
	}
	if !strings.HasPrefix(contentType, "text/event-stream") {
		t.Fatalf("Content-Type = %q, mau text/event-stream", contentType)
	}

	var firstThinking, firstSQL = -1, -1
	for i, f := range frames {
		if f.Event == "thinking" && firstThinking < 0 {
			firstThinking = i
		}
		if f.Event == "sql" && firstSQL < 0 {
			firstSQL = i
		}
	}

	if firstThinking < 0 {
		t.Fatalf("tidak ada event `thinking`. frames: %+v", frames)
	}
	if firstSQL < 0 {
		t.Fatalf("tidak ada event `sql`. frames: %+v", frames)
	}
	if firstThinking > firstSQL {
		t.Errorf("`thinking` (idx %d) muncul setelah `sql` (idx %d) — streaming tidak berguna",
			firstThinking, firstSQL)
	}

	// Potongan reasoning harus sampai sebagai BEBERAPA event, bukan satu
	// gumpalan di akhir.
	if n := len(eventsNamed(frames, "thinking")); n < 2 {
		t.Errorf("cuma %d event thinking — delta tidak diteruskan per potongan", n)
	}
}

// TestAskStreamSQLMatchesNonStreaming menjaga /ask dan /ask/stream tidak
// berpisah jalan. Keduanya memakai planner, guard, dan renderer yang sama,
// jadi SQL yang keluar untuk pertanyaan yang sama HARUS identik.
func TestAskStreamSQLMatchesNonStreaming(t *testing.T) {
	cat := loadCatalog(t)
	body := `{"question": "sama tapi weekly", "prior_intent": ` + priorIntentJSON + `}`

	_, plain := postJSON(t, NewRouterFull(cat, &fakeLLM{content: priorIntentJSON}, "", "", ""),
		"/api/v1/ask", body)

	_, _, frames := askStream(t, NewRouterFull(cat, &fakeLLM{content: priorIntentJSON}, "", "", ""), body)

	sqlEvents := eventsNamed(frames, "sql")
	if len(sqlEvents) != 1 {
		t.Fatalf("mau tepat 1 event sql, dapat %d", len(sqlEvents))
	}

	want, _ := plain["sql"].(string)
	got, _ := sqlEvents[0].Data["sql"].(string)

	if want == "" {
		t.Fatalf("/ask tidak mengembalikan sql")
	}
	if got != want {
		t.Errorf("SQL beda antara /ask dan /ask/stream:\n/ask:        %s\n/ask/stream: %s", want, got)
	}
}

// TestAskStreamAlwaysEndsWithDone memastikan klien selalu punya penanda akhir.
// Tanpa ini, UI tidak pernah tahu kapan harus mematikan indikator "sedang
// berjalan" dan spinner-nya menggantung selamanya.
func TestAskStreamAlwaysEndsWithDone(t *testing.T) {
	cat := loadCatalog(t)
	h := NewRouterFull(cat, &fakeLLM{content: priorIntentJSON}, "", "", "")

	_, _, frames := askStream(t, h, `{
		"question": "sama tapi weekly",
		"prior_intent": `+priorIntentJSON+`
	}`)

	if len(frames) == 0 {
		t.Fatal("tidak ada frame sama sekali")
	}
	last := frames[len(frames)-1]
	if last.Event != "done" {
		t.Errorf("frame terakhir = %q, mau `done`. frames: %+v", last.Event, frames)
	}
	if _, ok := last.Data["trace_id"]; !ok {
		t.Errorf("event done tanpa trace_id: %+v", last.Data)
	}
}

// slowLLM meniru model yang masih menalar saat deadline server habis.
type slowLLM struct{ fakeLLM }

func (s *slowLLM) CompleteStream(ctx context.Context, req llm.Request, onDelta func(llm.Delta)) (llm.Response, error) {
	if onDelta != nil {
		onDelta(llm.Delta{Reasoning: "baru mulai mikir…"})
	}
	<-ctx.Done() // menggantung sampai deadline/pembatalan
	return llm.Response{}, ctx.Err()
}

// TestAskStreamSelaluMenutupSaatDeadline mengunci bug yang bikin spinner
// menggantung.
//
// Saat middleware.Timeout habis, klien MASIH tersambung dan menunggu. Versi
// pertama endpoint ini menyamakan deadline server dengan "klien pergi" lalu
// menutup stream tanpa frame penutup apa pun — UI tidak pernah tahu harus
// berhenti, dan penghitungnya terus berjalan sampai 856 detik padahal stream
// sudah mati sejak detik ke-330.
//
// Kontraknya: apa pun sebabnya, stream WAJIB berakhir dengan `error` atau `done`.
func TestAskStreamSelaluMenutupSaatDeadline(t *testing.T) {
	cat := loadCatalog(t)
	h := NewRouterFull(cat, &slowLLM{fakeLLM{content: priorIntentJSON}}, "", "", "")

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/ask/stream",
		strings.NewReader(`{"question":"sama tapi weekly","prior_intent":`+priorIntentJSON+`}`)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	frames := parseSSE(t, rec.Body.String())
	if len(frames) == 0 {
		t.Fatal("stream kosong — klien tidak diberi tahu apa pun")
	}

	last := frames[len(frames)-1]
	if last.Event != "error" && last.Event != "done" {
		t.Fatalf("frame terakhir = %q; stream ditutup tanpa penanda akhir, "+
			"spinner di UI akan menggantung. frames: %+v", last.Event, frames)
	}
}

// TestAskStreamRejectsEmptyQuestion memastikan validasi input tidak dilewati
// hanya karena responsnya berbentuk stream.
func TestAskStreamRejectsEmptyQuestion(t *testing.T) {
	cat := loadCatalog(t)
	h := NewRouterFull(cat, &fakeLLM{content: priorIntentJSON}, "", "", "")

	req := httptest.NewRequest(http.MethodPost, "/api/v1/ask/stream",
		strings.NewReader(`{"question": "   "}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, mau 400. body: %s", rec.Code, rec.Body.String())
	}
}
