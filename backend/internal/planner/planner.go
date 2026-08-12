// Package planner menerjemahkan pertanyaan bahasa manusia menjadi QueryIntent.
//
// Alur: retrieve kandidat -> BuildSchema (enum = kandidat) -> panggil LLM
// dengan guided_json -> unmarshal -> validasi terhadap catalog.
package planner

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"regexp"
	"sort"
	"strings"
	"time"

	"kpi-sql-ai/backend/internal/catalog"
	"kpi-sql-ai/backend/internal/llm"
	"kpi-sql-ai/backend/internal/retriever"
)

// Planner menerjemahkan pertanyaan NL menjadi QueryIntent.
type Planner struct {
	cat       *catalog.Catalog
	llmClient llm.Client
	retriever *retriever.Retriever

	// now bisa diganti supaya "hari ini" dapat dikunci.
	//
	// Tanpa ini, gold case yang memakai tanggal relatif ("minggu lalu",
	// "3 bulan terakhir") memberi hasil berbeda tiap hari dan eval M6 tidak
	// pernah deterministik. Default time.Now.
	now func() time.Time
}

// SetClock mengunci acuan "hari ini". Dipakai cmd/evalrun untuk gold case
// yang punya field eval_date.
func (p *Planner) SetClock(fn func() time.Time) {
	if fn != nil {
		p.now = fn
	}
}

func (p *Planner) today() time.Time {
	if p.now == nil {
		return time.Now().UTC()
	}
	return p.now().UTC()
}

// New creates a new Planner with retriever initialized from catalog dir.
func New(cat *catalog.Catalog, llmClient llm.Client) *Planner {
	return NewWithCache(cat, llmClient, "")
}

// NewWithCache creates a Planner with embedding cache at the specified path.
//
// llmClient diteruskan ke retriever supaya embedding pertanyaan benar-benar
// dihitung — tanpa ini retrieval jatuh ke keyword-only dan sinonim Bahasa
// Indonesia yang tidak terdaftar di alias tidak akan pernah ketemu.
func NewWithCache(cat *catalog.Catalog, llmClient llm.Client, cachePath string) *Planner {
	return &Planner{
		cat:       cat,
		llmClient: llmClient,
		retriever: retriever.NewWithClient(cat, cachePath, llmClient),
	}
}

// Trace adalah informasi PROSES, bukan bagian dari intent.
//
// Sengaja dipisah dari QueryIntent: intent dikirim balik oleh klien ke /render
// dan /execute, jadi menaruh jejak penalaran di dalamnya berarti mengirim ribuan
// token bolak-balik untuk data yang hanya dipakai buat ditampilkan.
type Trace struct {
	// Reasoning kosong untuk model non-reasoning, dan juga saat jawabannya
	// datang dari gate ambiguitas (yang tidak memanggil LLM sama sekali).
	Reasoning       string `json:"reasoning,omitempty"`
	ReasoningTokens int    `json:"reasoning_tokens,omitempty"`
	PromptTokens    int    `json:"prompt_tokens,omitempty"`
	OutputTokens    int    `json:"output_tokens,omitempty"`
	// LLMDurationMS hanya mencakup panggilan LLM, bukan retrieval maupun
	// render. Dipisah supaya jelas ke mana waktunya pergi.
	LLMDurationMS int64 `json:"llm_duration_ms,omitempty"`
	// LLMCalls 0 berarti dijawab gate deterministik tanpa LLM; 2 berarti
	// validasi gagal sekali dan planner melakukan retry.
	LLMCalls int `json:"llm_calls"`
}

// Phase menandai tahap pipeline yang sedang berjalan.
//
// Dipakai UI untuk memberi tahu user apa yang terjadi selama menunggu — pada
// model reasoning, jeda itu bisa 60 detik lebih.
type Phase string

const (
	PhaseRetrieval  Phase = "retrieval"  // mencari kandidat metric/dimensi/filter
	PhaseCandidates Phase = "candidates" // kandidat ketemu, jumlahnya dilaporkan
	PhaseThinking   Phase = "thinking"   // LLM sedang menalar
	PhaseValidating Phase = "validating" // intent diperiksa terhadap katalog
	PhaseRetry      Phase = "retry"      // validasi gagal, mencoba sekali lagi
)

// EventKind membedakan pengumuman tahap dari aliran penalaran.
type EventKind string

const (
	EventPhase    EventKind = "phase"
	EventThinking EventKind = "thinking"
)

// Event adalah kabar kemajuan dari PlanStream.
type Event struct {
	Kind EventKind
	// Phase terisi saat Kind == EventPhase.
	Phase Phase
	// Delta terisi saat Kind == EventThinking: satu potongan penalaran model.
	Delta string
	// MetricCount terisi pada PhaseCandidates.
	MetricCount int
}

// Plan converts a natural language question into a QueryIntent.
//
// prior boleh nil. Kalau diisi, pertanyaan diperlakukan sebagai REFINEMENT dari
// intent sebelumnya ("sama tapi weekly", "naikin ke level region") — tanpa ini
// tiga dari lima pertanyaan skrip demo tidak mungkin dijawab.
func (p *Planner) Plan(ctx context.Context, question string, prior *QueryIntent) (*QueryIntent, error) {
	intent, _, err := p.PlanWithTrace(ctx, question, prior)
	return intent, err
}

// PlanWithTrace sama dengan Plan, plus jejak proses untuk ditampilkan di UI.
//
// Memakai jalur LLM non-streaming. Dipakai /ask dan eval harness.
func (p *Planner) PlanWithTrace(ctx context.Context, question string, prior *QueryIntent) (*QueryIntent, *Trace, error) {
	return p.planStream(ctx, question, prior, nil)
}

// PlanStream sama dengan PlanWithTrace, tapi melaporkan kemajuan lewat onEvent
// selagi berjalan — termasuk penalaran model per potongan.
//
// onEvent dipanggil SINKRON. Jangan melakukan kerja berat di dalamnya: setiap
// penundaan menahan pembacaan chunk berikutnya dari server inference.
//
// onEvent boleh nil, tapi kalau nil pakai PlanWithTrace saja — perbedaannya
// bukan cuma callback, melainkan streaming vs tidak.
func (p *Planner) PlanStream(ctx context.Context, question string, prior *QueryIntent, onEvent func(Event)) (*QueryIntent, *Trace, error) {
	return p.planStream(ctx, question, prior, onEvent)
}

func (p *Planner) planStream(ctx context.Context, question string, prior *QueryIntent, onEvent func(Event)) (*QueryIntent, *Trace, error) {
	emit := func(e Event) {
		if onEvent != nil {
			onEvent(e)
		}
	}
	emitPhase := func(ph Phase) { emit(Event{Kind: EventPhase, Phase: ph}) }

	// onDelta nil kalau tidak ada pendengar — itu yang memilih jalur
	// non-streaming di completeAndParse.
	var onDelta func(llm.Delta)
	if onEvent != nil {
		onDelta = func(d llm.Delta) {
			// Hanya reasoning yang diteruskan. `d.Content` adalah pecahan JSON
			// QueryIntent — menampilkannya mentah ke user cuma bikin bingung,
			// dan bentuk akhirnya toh dikirim sebagai intent utuh.
			if d.Reasoning != "" {
				emit(Event{Kind: EventThinking, Delta: d.Reasoning})
			}
		}
	}

	tr := &Trace{}
	emitPhase(PhaseRetrieval)
	// 0. Bangun embedding kalau belum ada (sekali saja, lalu di-cache ke disk).
	//    Kalau gagal, retrieval tetap jalan keyword-only — degradasi ini
	//    disengaja dan dicatat, bukan diabaikan diam-diam.
	if err := p.retriever.EnsureEmbeddings(ctx); err != nil {
		log.Printf("[planner] embedding tidak tersedia, retrieval keyword-only: %v", err)
	}

	// 1. Retrieve candidate metrics, dimensions, filters.
	candidates := p.retriever.Retrieve(ctx, question, 25)

	metricIDs := make([]string, 0)
	dimIDs := make([]string, 0)
	filterIDs := make([]string, 0)
	topMetricScore := 0.0

	for _, c := range candidates {
		switch c.Type {
		case "metric":
			if len(metricIDs) == 0 {
				topMetricScore = c.Score
			}
			metricIDs = append(metricIDs, c.ID)
		case "dimension":
			dimIDs = append(dimIDs, c.ID)
		case "filter":
			filterIDs = append(filterIDs, c.ID)
		}
	}

	// Buang kandidat yang teknologinya tidak diminta SEBELUM enum dibangun.
	// Dilakukan di sini, bukan setelah gate ambiguitas, supaya topMetricScore
	// di atas tetap dihitung dari peringkat retrieval yang utuh.
	metricIDs = filterMetricsByTech(question, metricIDs, p.cat)

	emit(Event{Kind: EventPhase, Phase: PhaseCandidates, MetricCount: len(metricIDs)})

	// 1a. GATE AMBIGUITAS (P5) — dijalankan SEBELUM LLM dipanggil.
	//
	// Model terbukti menebak alih-alih bertanya: di baseline 2026-07-29,
	// "hapus tabel meas_4g_daily" dijawab metrics=[cssr] dan "spectral
	// efficiency" dijawab metrics=[traffic_erl]. Prompt sudah memintanya
	// mengisi clarification_needed dan itu tetap diabaikan — jadi penegakannya
	// dipindah ke Go, tempat model tidak bisa mengabaikannya (pola yang sama
	// dengan P3: aturan di kode, bukan di prompt).
	if unmapped, ok := detectThresholdClause(question); ok {
		intent, err := p.clarify(
			"Filter berdasarkan ambang nilai KPI (HAVING) belum didukung. "+
				"Metric apa yang ingin ditampilkan, dan pada level apa? Penyaringan "+
				"ambangnya bisa dilakukan pada hasilnya.",
			question, unmapped, metricIDs)
		return intent, tr, err
	}

	if prior == nil && topMetricScore < minMetricScore {
		// Ambang HANYA berlaku untuk pertanyaan berdiri sendiri. Pertanyaan
		// refinement ("sama tapi weekly", "naikin ke level region") memang tidak
		// menyebut metric, jadi skornya rendah — diukur 0.205 dan 0.209, yaitu
		// rentang yang SAMA dengan pertanyaan yang harus ditolak. Tanpa penjaga
		// prior == nil, gate ini mematikan tiga pertanyaan inti skrip demo.
		// Saran memakai kandidat retrieval kalau ADA, dan jatuh ke katalog kalau
		// kosong (clarify menangani fallback-nya).
		//
		// Sebelumnya saran SELALU diambil dari katalog, dengan alasan "pada skor
		// serendah ini peringkatnya tidak bermakna". Alasan itu benar untuk
		// pertanyaan seperti "cek kpi puma hari ini" — diukur ulang 2026-08-01,
		// pertanyaan itu menghasilkan NOL kandidat metric, jadi fallback-nya
		// memang tetap jalan.
		//
		// Tapi aturannya kelewat luas. "throughput per site Desember 2023" juga
		// di bawah ambang, dan kandidatnya justru berguna: kelima teratas
		// semuanya metric throughput (termasuk user_dl_throughput_kbps), skor
		// 0.240 rata. Sementara fallback katalog mengurutkan ID secara abjad,
		// dan sejak katalog jadi 59 metric isinya jadi "availability_5g,
		// average_cqi, average_cqi_5g, average_cqi_64qam_5g, call_drop_rate" —
		// tidak satu pun berhubungan dengan throughput.
		//
		// Daftar abjad bukan saran; itu cuma lima ID pertama.
		intent, err := p.clarify(
			"Belum jelas metric mana yang dimaksud. Sebutkan nama KPI-nya secara "+
				"spesifik — misalnya \"cell availability per site hari ini\" atau "+
				"\"CSSR per region bulan lalu\". Kata umum seperti \"KPI\" atau "+
				"\"performansi\" belum cukup untuk memilih.",
			question, nil, metricIDs)
		return intent, tr, err
	}

	// Metric dari intent sebelumnya WAJIB tetap ada di enum, kalau tidak
	// refinement seperti "naikin ke level region" akan kehilangan metric-nya
	// (pertanyaannya sendiri tidak menyebut metric apa pun).
	if prior != nil {
		metricIDs = unionPreserveOrder(metricIDs, prior.Metrics)
		dimIDs = unionPreserveOrder(dimIDs, prior.Dimensions)
		for _, f := range prior.Filters {
			filterIDs = unionPreserveOrder(filterIDs, []string{f.Field})
		}
	}

	if len(metricIDs) == 0 {
		intent, err := p.clarify(
			"Tidak ada metric yang cocok dengan pertanyaan itu. Metric mana yang dimaksud?",
			question, nil, nil)
		return intent, tr, err
	}

	// Fallback diambil dari catalog, bukan ID hardcoded — kalau catalog berubah,
	// daftar hardcoded diam-diam jadi salah.
	if len(dimIDs) == 0 {
		dimIDs = p.cat.AllDimensionIDs()
	}
	if len(filterIDs) == 0 {
		filterIDs = p.cat.AllFilterIDs()
	}

	// 2. Build dynamic JSON schema (anti-hallucination).
	schema := BuildSchema(metricIDs, dimIDs, filterIDs)

	// 3-4. Call LLM with guided decoding.
	//
	// System prompt sengaja TIDAK bergantung pada prior: menjaganya identik
	// antar request membuat KV cache LM Studio tetap terpakai. Konteks
	// refinement ikut di pesan user. Lihat buildPriorContext.
	req := llm.Request{
		System:     buildSystemPrompt(p.today()),
		SchemaName: "query_intent",
		JSONSchema: schema,
		Messages: []llm.Message{
			{Role: "user", Content: buildPriorContext(prior) + question},
		},
	}

	emitPhase(PhaseThinking)
	intent, resp, err := p.completeAndParse(ctx, req, prior, onDelta)
	tr.record(resp)
	if err != nil {
		return nil, tr, err
	}

	// 5. Validate. Kalau gagal, retry SEKALI dengan pesan validator disuntikkan
	//    balik — lalu VALIDASI ULANG. Versi sebelumnya tidak memvalidasi ulang
	//    dan mengabaikan error unmarshal, sehingga intent invalid bisa lolos
	//    keluar dengan err == nil.
	emitPhase(PhaseValidating)
	valErr := ValidateIntent(*intent, p.cat)
	if valErr != nil {
		req.Messages = append(req.Messages,
			llm.Message{Role: "assistant", Content: resp.Content},
			llm.Message{Role: "user", Content: fmt.Sprintf(
				"Validasi gagal: %v. Perbaiki dan keluarkan JSON yang benar.", valErr)},
		)

		emitPhase(PhaseRetry)
		retryIntent, retryResp, retryErr := p.completeAndParse(ctx, req, prior, onDelta)
		tr.record(retryResp)
		if retryErr == nil {
			if valErr2 := ValidateIntent(*retryIntent, p.cat); valErr2 == nil {
				retryIntent.Candidates = metricIDs
				return retryIntent, tr, nil
			} else {
				valErr = valErr2
			}
		}

		// Masih gagal setelah retry: JANGAN kembalikan intent rusak seolah
		// valid. Minta klarifikasi (P5).
		//
		// Sarannya memakai kandidat retrieval, bukan katalog urut abjad. Jalur
		// ini justru yang paling butuh saran bagus: model SUDAH mencoba dua kali
		// dan gagal, jadi user perlu tahu pilihan apa yang sebenarnya ada.
		// Terlihat nyata 2026-08-01 pada "cssr 2g, 4g, 5g" — user disodori
		// "availability_5g, average_cqi, average_cqi_5g, average_cqi_64qam_5g,
		// call_drop_rate", lima ID pertama menurut abjad, tidak satu pun CSSR.
		clarified, err := p.clarify(fmt.Sprintf(
			"Belum bisa memetakan pertanyaan itu ke katalog: %v. Bisa diperjelas?", valErr),
			question, nil, metricIDs)
		return clarified, tr, err
	}

	// PASS PERBAIKAN FILTER.
	//
	// Menyala HANYA kalau pertanyaan menyebut kode entitas yang tidak terpasang
	// — pertanyaan biasa tidak membayar latency apa pun. Lihat repairFilters
	// untuk alasan kenapa ini panggilan terpisah dan bukan aturan prompt lagi.
	if DetectFilterHilang(question, *intent) != "" {
		emitPhase(PhaseRetry)
		fixed, fixResp, ferr := p.repairFilters(ctx, question, filterIDs)
		tr.record(fixResp)
		switch {
		case ferr != nil:
			// Gagal memperbaiki BUKAN alasan menggagalkan pertanyaan: intent
			// aslinya sah, cuma kurang filter. Peringatan DetectFilterHilang
			// tetap muncul ke user lewat lapisan API.
			log.Printf("[planner] pass perbaikan filter gagal, intent dipakai apa adanya: %v", ferr)
		case len(fixed) > 0:
			asli := intent.Filters
			intent.Filters = mergeFilters(asli, fixed)
			// Divalidasi ULANG. Filter hasil perbaikan tetap harus lolos
			// aturan yang sama dengan filter dari panggilan pertama; kalau
			// tidak, perbaikan ini jadi celah yang melewati validasi.
			if verr := ValidateIntent(*intent, p.cat); verr != nil {
				log.Printf("[planner] filter hasil perbaikan ditolak validasi, dikembalikan: %v", verr)
				intent.Filters = asli
			}
		}
	}

	// Busy hour untuk teknologi yang tidak punya tabelnya (P5).
	//
	// Ditaruh DI SINI, bukan di lapisan API, supaya evalrun dan /ask memakai
	// gate yang sama persis — angka eval tidak ada gunanya kalau mengukur jalur
	// yang berbeda dari yang dipakai user.
	if pesan := DetectVarianTidakTersedia(question, *intent, p.cat); pesan != "" {
		clarified, err := p.clarify(pesan, question, nil, metricIDs)
		return clarified, tr, err
	}

	intent.Candidates = metricIDs
	return intent, tr, nil
}

// record menambahkan satu panggilan LLM ke jejak.
//
// Reasoning ditimpa (bukan digabung): kalau ada retry, yang relevan untuk
// ditampilkan adalah penalaran percobaan TERAKHIR — itu yang menghasilkan
// jawaban di layar.
func (t *Trace) record(resp llm.Response) {
	t.LLMCalls++
	t.PromptTokens += resp.PromptTokens
	t.OutputTokens += resp.OutputTokens
	t.ReasoningTokens += resp.ReasoningTokens
	t.LLMDurationMS += resp.Duration.Milliseconds()
	if resp.Reasoning != "" {
		t.Reasoning = resp.Reasoning
	}
}

// completeAndParse memanggil LLM, mem-parsing JSON, me-resolve tanggal, dan
// menggabungkan dengan intent sebelumnya kalau ini refinement.
//
// onDelta boleh nil. Kalau nil, jalur NON-streaming (Complete) yang dipakai —
// ini jalur eval, dan sengaja dipertahankan apa adanya supaya hasil baseline
// tidak ikut bergeser saat streaming ditambahkan.
func (p *Planner) completeAndParse(ctx context.Context, req llm.Request, prior *QueryIntent, onDelta func(llm.Delta)) (*QueryIntent, llm.Response, error) {
	var (
		resp llm.Response
		err  error
	)
	if onDelta == nil {
		resp, err = p.llmClient.Complete(ctx, req)
	} else {
		resp, err = p.llmClient.CompleteStream(ctx, req, onDelta)
	}
	if err != nil {
		return nil, resp, fmt.Errorf("panggilan LLM gagal: %w", err)
	}

	var intent QueryIntent
	if err := json.Unmarshal([]byte(resp.Content), &intent); err != nil {
		return nil, resp, fmt.Errorf("output LLM bukan JSON valid: %w (raw: %.500s)", err, resp.Content)
	}

	// Dibersihkan SEBELUM merge dan validasi — lihat catatan di NormalizeIntent.
	NormalizeIntent(&intent)

	if prior != nil {
		mergeWithPrior(&intent, prior)
	}
	if err := resolveDates(&intent, p.today()); err != nil {
		return nil, resp, err
	}

	return &intent, resp, nil
}

// NormalizeIntent membuang pengulangan yang tidak berarti dari intent.
//
// KENAPA INI PENTING, BUKAN SEKADAR KERAPIAN:
//
// ValidateIntent MENOLAK metric kembar ("metric %q disebut lebih dari sekali").
// Model rutin menghasilkannya — terlihat langsung pada pertanyaan lintas
// teknologi seperti "cssr per region 2g, 4g, 5g", di mana `cssr` keluar dua
// kali. Tanpa pembersihan di sini, satu kebiasaan sepele model berubah jadi:
//
//	panggilan LLM #1  -> ditolak validator
//	panggilan LLM #2  -> ditolak lagi (retry mengulang kebiasaan yang sama)
//	                  -> user menerima jalan buntu "bisa diperjelas?"
//
// Terukur di layar user: 126 detik, dua panggilan, dan tidak ada SQL sama
// sekali — untuk pertanyaan yang sebenarnya sudah dipetakan dengan BENAR.
//
// Diselipkan sebelum validasi supaya duplikat tidak pernah sampai ke validator.
// Pengulangan di sini tidak pernah ambigu: ["cssr","cssr"] tidak mungkin
// berarti apa pun selain ["cssr"].
func NormalizeIntent(intent *QueryIntent) {
	if intent == nil {
		return
	}
	intent.Metrics = dedupeStrings(intent.Metrics)
	intent.Dimensions = dedupeStrings(intent.Dimensions)
	intent.Filters = DedupeFilters(intent.Filters)
	intent.OrderBy = dedupeOrderBy(intent.OrderBy)

	// Slice nil di Go menjadi `null` di JSON, BUKAN `[]`.
	//
	// `filters` dan `order_by` tidak ada di daftar `required` JSON Schema, jadi
	// model boleh menghilangkannya sama sekali — dan sering begitu. Hasilnya
	// intent yang sah tapi mengirim `"filters": null` ke frontend, yang lalu
	// mati dengan "Cannot read properties of null (reading 'length')" pada
	// `intent.filters.length`.
	//
	// Terlihat pada SETIAP pertanyaan tanpa filter setelah reasoning dimatikan:
	// jawaban yang lebih ringkas berarti field opsional lebih sering hilang.
	//
	// Kontraknya ditegakkan DI SINI, bukan dengan menambal setiap pembacaan di
	// frontend: array di JSON keluaran kita tidak boleh pernah null.
	if intent.Metrics == nil {
		intent.Metrics = []string{}
	}
	if intent.Dimensions == nil {
		intent.Dimensions = []string{}
	}
	if intent.Filters == nil {
		intent.Filters = []Filter{}
	}
	if intent.OrderBy == nil {
		intent.OrderBy = []OrderSpec{}
	}
}

// dedupeStrings membuang pengulangan, urutan kemunculan pertama dipertahankan.
//
// Urutan itu bermakna: ia menentukan urutan kolom di SELECT, jadi tidak boleh
// diurutkan ulang.
func dedupeStrings(in []string) []string {
	if len(in) < 2 {
		return in
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

// dedupeOrderBy membuang klausa urutan yang berulang untuk field yang sama.
//
// Yang PERTAMA menang: ORDER BY dijalankan kiri-ke-kanan, jadi klausa kedua
// untuk field yang sama tidak pernah berpengaruh apa pun di Postgres.
func dedupeOrderBy(in []OrderSpec) []OrderSpec {
	if len(in) < 2 {
		return in
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]OrderSpec, 0, len(in))
	for _, ob := range in {
		if _, dup := seen[ob.Field]; dup {
			continue
		}
		seen[ob.Field] = struct{}{}
		out = append(out, ob)
	}
	return out
}

// DedupeFilters membuang filter yang PERSIS sama — field, operator, dan
// kumpulan nilai yang identik.
//
// Model terbukti mengeluarkan filter kembar. Pada pengujian langsung ke
// qwen3.6-35b-a3b, pertanyaan "CSSR sama payload per site di region PUMA,
// Desember 2023" menghasilkan {region, eq, [puma]} DUA KALI dalam satu intent.
// Renderer merender setiap elemen apa adanya (lihat loop di renderer.Render),
// jadi tanpa pembersihan ini SQL yang tampil di layar berisi dua kondisi
// identik: `... AND region = $3 AND region = $4`.
//
// Hasil query-nya tidak salah, tapi SQL itulah produk yang dibaca dan
// diperiksa client sebelum dijalankan (P4) — jadi bentuknya bukan urusan
// kosmetik.
//
// HANYA duplikat persis yang dibuang. Filter dengan field sama tapi nilai
// berbeda dibiarkan apa adanya: itu bisa saja disengaja, dan menggabungkannya
// diam-diam berarti menebak maksud user.
//
// Dipanggil di DUA tempat, dan keduanya perlu:
//
//   - planner.completeAndParse — supaya INTENT yang dikirim ke klien bersih.
//     Kalau tidak, intent editor menampilkan dua baris filter identik.
//   - renderer.Render — supaya SQL bersih di SEMUA jalur. /render dan /execute
//     menerima intent langsung dari klien tanpa melewati planner sama sekali,
//     jadi pembersihan di planner saja meninggalkan dua pintu terbuka.
func DedupeFilters(filters []Filter) []Filter {
	if len(filters) < 2 {
		return filters
	}

	seen := make(map[string]struct{}, len(filters))
	out := make([]Filter, 0, len(filters))

	for _, f := range filters {
		// Nilai diurutkan HANYA untuk membentuk kunci — filter aslinya tidak
		// disentuh. Tanpa ini, ["A","B"] dan ["B","A"] lolos sebagai dua filter
		// berbeda padahal artinya sama persis.
		vals := append([]string(nil), f.Values...)
		sort.Strings(vals)

		key := f.Field + "\x00" + f.Operator + "\x00" + strings.Join(vals, "\x01")
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, f)
	}

	return out
}

// mergeWithPrior mengisi field yang kosong dari intent sebelumnya.
//
// Prompt sudah meminta model mengeluarkan intent LENGKAP hasil penerapan
// perubahan; ini jaring pengaman kalau ada field yang tetap kosong.
func mergeWithPrior(intent, prior *QueryIntent) {
	if len(intent.Metrics) == 0 {
		intent.Metrics = prior.Metrics
	}
	if len(intent.Dimensions) == 0 {
		intent.Dimensions = prior.Dimensions
	}
	if intent.TimeGrain == "" {
		intent.TimeGrain = prior.TimeGrain
	}
	if intent.DateFrom == "" {
		intent.DateFrom = prior.DateFrom
	}
	if intent.DateTo == "" {
		intent.DateTo = prior.DateTo
	}
	if len(intent.Filters) == 0 {
		intent.Filters = prior.Filters
	}
	if len(intent.OrderBy) == 0 {
		intent.OrderBy = prior.OrderBy
	}
	if intent.Limit == 0 {
		intent.Limit = prior.Limit
	}
}

// minMetricScore adalah skor hybrid minimum yang dianggap "benar-benar cocok".
//
// Angkanya dari pengukuran, bukan tebakan. Skor metric teratas pada konfigurasi
// yang dipakai server (keyword + embedding, cache katalog 15 metric):
//
//	pertanyaan sehat  : 2.096 (terendah, g013) .. 4.380 (g001)
//	pertanyaan ditolak: 0.216 (g017) .. 0.639 (g018)
//
// Jurangnya lebar (0.64 -> 2.10), jadi 1.0 memisahkan keduanya tanpa satu pun
// false positive pada gold set. Kalau katalog tumbuh jauh lebih besar, UKUR
// ULANG lewat TestHybridScoreSeparation di internal/retriever — jangan
// menyetel angka ini berdasarkan perasaan.
//
// CATATAN: gate berbasis SELISIH skor (top1 vs top2) sempat dipertimbangkan dan
// terbukti KEBALIK — selisih paling rapat justru milik pertanyaan sehat
// ("hosr sama csfb" 5.1%, "rrc setup sr" 8.3%), sementara pertanyaan yang harus
// ditolak selisihnya lebar. Jangan diulang.
const minMetricScore = 1.0

// clarify membangun respons klarifikasi (P5) dengan saran metric.
//
// suggestFrom boleh nil; kalau kosong, sarannya diambil dari katalog.
func (p *Planner) clarify(message, question string, unmapped, suggestFrom []string) (*QueryIntent, error) {
	if len(suggestFrom) == 0 {
		suggestFrom = p.cat.AllMetricIDs()
	}
	if len(unmapped) == 0 {
		unmapped = []string{question}
	}
	return &QueryIntent{
		ClarificationNeeded: message,
		Unmapped:            unmapped,
		Suggestions:         suggestFrom[:min(5, len(suggestFrom))],
	}, nil
}

// thresholdWords adalah kata pembanding yang menandakan filter ambang KPI —
// yaitu HAVING, yang ADA DI LUAR SCOPE PoC (PLAN.md §10).
//
// Tanpa deteksi ini model menjawab "site mana yang CSSR-nya di bawah 95%"
// dengan intent CSSR biasa: klausa ambangnya hilang diam-diam, dan user
// menerima daftar SEMUA site seolah itu jawabannya.
var thresholdWords = []string{
	"di bawah", "dibawah", "di atas", "diatas",
	"kurang dari", "lebih dari", "lebih besar", "lebih kecil",
	"below", "above", "less than", "greater than", "under ", "over ",
	"<", ">",
}

// detectThresholdClause melaporkan apakah pertanyaan meminta filter ambang.
//
// Syaratnya kata pembanding DAN angka. Angka saja tidak cukup — "top 20",
// "3 bulan terakhir", dan "minggu pertama Desember 2023" semuanya mengandung
// angka tanpa bermaksud menyaring nilai KPI.
func detectThresholdClause(question string) ([]string, bool) {
	q := strings.ToLower(question)

	hasWord := false
	for _, w := range thresholdWords {
		if strings.Contains(q, w) {
			hasWord = true
			break
		}
	}
	if !hasWord {
		return nil, false
	}

	for _, r := range q {
		if r >= '0' && r <= '9' {
			return []string{"threshold filter"}, true
		}
	}
	return nil, false
}

// techPatterns memetakan sebutan teknologi di pertanyaan ke label tabel.
//
// Batas kata (\b) BUKAN hiasan. Tanpa itu, "5g" ikut cocok di dalam
// `payload_mbyte_5g` — dan pertanyaan lanjutan dari tombol klarifikasi memang
// berisi puluhan ID metric mentah. Di Go `_` termasuk karakter kata, jadi
// `\b5g\b` tepat TIDAK cocok di `_5g` tapi tetap cocok di "region 2g, 4g, 5g".
var techPatterns = []struct {
	tech string
	re   *regexp.Regexp
}{
	{"2G", regexp.MustCompile(`\b(2g|gsm)\b`)},
	{"4G", regexp.MustCompile(`\b(4g|lte)\b`)},
	{"5G", regexp.MustCompile(`\b(5g|nr)\b`)},
}

// requestedTechs mengembalikan label teknologi yang disebut pertanyaan.
func requestedTechs(question string) []string {
	q := strings.ToLower(question)
	out := make([]string, 0, len(techPatterns))
	for _, tp := range techPatterns {
		if tp.re.MatchString(q) {
			out = append(out, tp.tech)
		}
	}
	return out
}

// filterMetricsByTech membuang kandidat yang teknologinya TIDAK diminta.
//
// KENAPA DI RETRIEVAL, BUKAN DI PROMPT:
// Terukur pada "…data tech 4g site level…" — 10 dari 22 kandidat yang masuk
// enum adalah metric 5G/2G, padahal pertanyaannya menyebut 4G secara eksplisit
// dan diulang lagi di kalimat berikutnya. Model lalu memilih
// ul_prb_utilization_5g untuk permintaan 4G, dan union gate memblokir seluruh
// jawaban.
//
// Enum adalah satu-satunya hal yang benar-benar MEMBATASI model (P2). Selama
// metric teknologi lain masih ada di sana, "jangan pilih 5G" cuma imbauan di
// prompt — dan prompt sudah terbukti diabaikan (pola yang sama dengan P3).
//
// Tidak menyaring apa pun kalau pertanyaan tidak menyebut teknologi, atau
// kalau penyaringan akan mengosongkan kandidat: kandidat yang salah teknologi
// masih lebih berguna daripada tidak ada kandidat sama sekali — user akan
// melihat peringatan dari DetectTechGaps.
func filterMetricsByTech(question string, metricIDs []string, cat *catalog.Catalog) []string {
	techs := requestedTechs(question)
	if len(techs) == 0 || len(metricIDs) == 0 {
		return metricIDs
	}

	want := make(map[string]bool, len(techs))
	for _, t := range techs {
		want[t] = true
	}

	kept := make([]string, 0, len(metricIDs))
	for _, id := range metricIDs {
		m, ok := cat.MetricByID(id)
		if !ok {
			continue
		}
		t, ok := cat.TableByID(m.Table)
		// Tabel tanpa label teknologi tidak bisa dinilai — biarkan lewat.
		if !ok || t.Tech == "" || want[t.Tech] {
			kept = append(kept, id)
		}
	}

	if len(kept) == 0 {
		return metricIDs
	}
	return kept
}

// DetectTechGaps melaporkan teknologi yang DISEBUT pertanyaan tapi tidak
// terwakili oleh satu pun metric terpilih.
//
// MASALAH YANG DIJAGA:
// "cssr per region 2g, 4g, 5g" dijawab metrics=["cssr"] — yang hanya 4G.
// Bagian "2g, 5g" hilang tanpa sepatah kata pun, dan user menerima tabel 4G
// seolah itu jawaban atas pertanyaannya. Aturan E di system prompt sudah
// meminta model mengisi clarification_needed untuk kasus ini dan model
// mengabaikannya — jadi penegakannya dipindah ke Go, pola yang sama dengan
// detectThresholdClause.
//
// Ini WARNING, bukan clarification, dan itu disengaja:
// detectThresholdClause memblokir karena HAVING tidak punya jawaban yang sah
// sama sekali. Di sini jawaban 4G-nya SAH — cuma tidak lengkap. Memblokirnya
// berarti menahan hasil yang benar; mendiamkannya berarti berbohong. Warning
// mengambil jalan yang tepat: SQL tetap keluar, kekurangannya terlihat.
// kodeEntitasPattern mengenali kode entitas yang ditulis user: huruf kapital
// diikuti angka, seperti AMB002, UPD012, NR2300.
//
// Sengaja SEMPIT. Pola yang lebih longgar (semua kata kapital) akan menangkap
// "PUMA", "CSSR", "2G" dan memunculkan peringatan palsu di hampir setiap
// pertanyaan — peringatan yang sering salah akan diabaikan user, dan setelah
// itu peringatan yang benar ikut tidak terbaca.
var kodeEntitasPattern = regexp.MustCompile(`\b[A-Z][A-Z0-9]*[0-9]{2,}\b`)

// DetectFilterHilang memperingatkan kalau pertanyaan menyebut kode entitas
// tapi tidak satu pun nilai itu terpasang sebagai filter.
//
// KENAPA PERLU: filter yang hilang TIDAK menghasilkan error. Query tetap jalan
// dan mengembalikan SELURUH jaringan, dan angkanya terlihat wajar — user tidak
// punya cara tahu bahwa "site UPD012" diabaikan. Terlihat langsung di uji UI
// 2026-08-04 dan terkunci sebagai gold g032.
//
// Ini PERINGATAN, bukan klarifikasi: intent-nya sendiri sah, dan sejak
// IntentEditor punya pemilih filter user bisa membetulkannya sendiri tanpa
// mengetik ulang pertanyaannya.
//
// TIDAK menebak nilai dan memasangnya sendiri. Menyuntikkan filter dari
// pencocokan teks berarti menaruh string pilihan mesin ke dalam WHERE
// berdasarkan tebakan — persis yang dilarang P2.
func DetectFilterHilang(question string, intent QueryIntent) string {
	kode := kodeEntitasPattern.FindAllString(question, -1)
	if len(kode) == 0 {
		return ""
	}

	terpasang := make(map[string]bool)
	for _, f := range intent.Filters {
		for _, v := range f.Values {
			terpasang[strings.ToUpper(strings.TrimSpace(v))] = true
		}
	}

	var hilang []string
	seen := make(map[string]bool)
	for _, k := range kode {
		if terpasang[k] || seen[k] {
			continue
		}
		seen[k] = true
		hilang = append(hilang, k)
	}
	if len(hilang) == 0 {
		return ""
	}

	return fmt.Sprintf(
		"Pertanyaan menyebut %s, tapi nilai itu TIDAK terpasang sebagai filter — "+
			"hasil di bawah mencakup seluruh jaringan, bukan hanya %s. "+
			"Tambahkan filternya lewat \"Ubah yang saya tangkap\".",
		strings.Join(hilang, ", "), strings.Join(hilang, ", "))
}

// filterRepairSchema membangun schema untuk PASS PERBAIKAN FILTER — panggilan
// LLM kedua yang tugasnya CUMA satu: mengambil filter dari pertanyaan.
func filterRepairSchema(filterIDs []string) map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"filters": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"field": map[string]any{"type": "string", "enum": filterIDs},
						"operator": map[string]any{"type": "string",
							"enum": []string{"eq", "in", "not_in", "like"}},
						"values": map[string]any{"type": "array",
							"items": map[string]any{"type": "string"}},
					},
					"required":             []string{"field", "operator", "values"},
					"additionalProperties": false,
				},
			},
		},
		"required":             []string{"filters"},
		"additionalProperties": false,
	}
}

const filterRepairPrompt = `Tugas kamu HANYA SATU: ambil filter dari pertanyaan.

Pertanyaan di bawah menyebut kode entitas (misalnya UPD012, AMB002) yang belum
terpasang sebagai filter. Keluarkan filter-nya.

ATURAN:
1. HANYA keluarkan JSON sesuai schema. TIDAK ada teks lain.
2. field HARUS dari enum. Kode site -> site_id, nama cell -> cell_name, dst.
3. operator SELALU "in", termasuk kalau nilainya cuma satu. Ini menyamakan
   bentuknya dengan filter dari panggilan utama; "eq" dan "in" satu nilai
   menghasilkan SQL yang setara, tapi dua bentuk untuk arti yang sama membuat
   intent tidak bisa dibandingkan antar-run.
4. values disalin PERSIS dari pertanyaan. JANGAN mengubah huruf besar/kecil,
   JANGAN melengkapi, JANGAN mengarang nilai yang tidak tertulis.
5. Kalau ternyata tidak ada filter yang jelas, keluarkan {"filters":[]}.

Abaikan metric, dimensi, dan tanggal — bagian itu sudah ditangani.`

// repairFilters menjalankan panggilan LLM KEDUA yang fokus pada filter saja.
//
// KENAPA PANGGILAN TERPISAH, BUKAN TAMBAHAN ATURAN DI PROMPT UTAMA:
// Sudah dicoba dan DIUKUR (2026-08-04, aturan L-N): gold set tidak bergerak,
// 23/31 sebelum dan sesudah. Pertanyaan seperti g032 menuntut model memutuskan
// tujuh hal sekaligus — metric lintas 3 teknologi, dimensi, varian, grain,
// tanggal, filter — dan filter yang jatuh duluan. Menambah aturan ke prompt
// yang sudah panjang mengulang hasil yang sama.
//
// KENAPA TIDAK SEMUA PERTANYAAN DIPECAH DUA:
// Panggilan kedua menambah latency, dan p95 sudah 6,2 detik terhadap gate 8
// detik. Pass ini HANYA menyala kalau DetectFilterHilang menemukan kode entitas
// yang tidak terpasang — pertanyaan biasa tidak membayar apa pun.
//
// ANTI-HALUSINASI: hasilnya divalidasi keras di Go. Nilai yang TIDAK muncul
// verbatim di pertanyaan DIBUANG. Model di sini cuma mengusulkan; yang
// menentukan tetap teks pertanyaan itu sendiri.
func (p *Planner) repairFilters(ctx context.Context, question string, filterIDs []string) ([]Filter, llm.Response, error) {
	if len(filterIDs) == 0 {
		return nil, llm.Response{}, nil
	}
	req := llm.Request{
		System:     filterRepairPrompt,
		SchemaName: "filter_repair",
		JSONSchema: filterRepairSchema(filterIDs),
		Messages:   []llm.Message{{Role: "user", Content: question}},
	}
	resp, err := p.llmClient.Complete(ctx, req)
	if err != nil {
		return nil, resp, err
	}

	var out struct {
		Filters []Filter `json:"filters"`
	}
	if err := json.Unmarshal([]byte(resp.Content), &out); err != nil {
		return nil, resp, fmt.Errorf("parse filter repair: %w", err)
	}
	return sanitizeFilterValues(question, out.Filters), resp, nil
}

// mergeFilters menggabungkan filter hasil pass perbaikan ke filter yang sudah
// ada.
//
// Filter ASLI selalu menang. Pass perbaikan hanya boleh MENAMBAH field yang
// belum terpasang, tidak menimpa: panggilan pertama melihat seluruh pertanyaan
// beserta konteks refinement, panggilan kedua cuma melihat teksnya. Membiarkan
// yang kedua menimpa berarti membuang konteks yang tidak dilihatnya.
func mergeFilters(asli, tambahan []Filter) []Filter {
	ada := make(map[string]bool, len(asli))
	for _, f := range asli {
		ada[f.Field] = true
	}
	out := append([]Filter(nil), asli...)
	for _, f := range tambahan {
		if ada[f.Field] {
			continue
		}
		ada[f.Field] = true
		out = append(out, f)
	}
	return out
}

// sanitizeFilterValues membuang nilai filter yang TIDAK muncul verbatim di
// pertanyaan.
//
// Ini gerbangnya, bukan sekadar pembersihan. Tanpa ini pass perbaikan jadi
// jalan masuk baru buat model menaruh string karangan ke dalam WHERE — persis
// yang dilarang P2, dan lebih berbahaya daripada filter yang hilang karena
// hasilnya terlihat spesifik.
//
// Perbandingan case-insensitive: user mengetik "upd012", data menyimpan
// "UPD012". Yang dijaga adalah nilainya BERASAL dari pertanyaan, bukan
// ejaannya.
func sanitizeFilterValues(question string, filters []Filter) []Filter {
	q := strings.ToUpper(question)
	out := make([]Filter, 0, len(filters))
	for _, f := range filters {
		keep := make([]string, 0, len(f.Values))
		for _, v := range f.Values {
			t := strings.TrimSpace(v)
			if t == "" {
				continue
			}
			if strings.Contains(q, strings.ToUpper(t)) {
				keep = append(keep, t)
			}
		}
		if len(keep) == 0 {
			continue
		}
		f.Values = keep
		out = append(out, f)
	}
	return out
}

// busyHourPattern mengenali permintaan busy hour di pertanyaan mentah.
//
// Sengaja longgar di sisi ejaan tapi ketat di sisi kata: "bh" sendirian TIDAK
// diikutkan karena terlalu sering muncul sebagai bagian kata lain.
var busyHourPattern = regexp.MustCompile(`(?i)\b(busy\s*hour|jam\s*sibuk|busyhour)\b`)

// DetectVarianTidakTersedia mendeteksi kombinasi (teknologi, varian) yang tidak
// punya tabel — nyatanya sekarang: busy hour untuk 2G.
//
// KENAPA DI PLANNER, PADAHAL RENDERER SUDAH PUNYA GATE-NYA:
// Renderer memang menolak lewat ErrVariantTidakTersedia, dan di jalur /ask itu
// berubah jadi klarifikasi dengan benar. Tapi keputusan "pertanyaan ini tidak
// bisa dijawab" adalah keputusan PLANNER (P5), dan menaruhnya di renderer
// membuat cmd/evalrun buta terhadapnya — evalrun menilai intent, tidak pernah
// merender. Terukur 2026-08-04 lewat gold g029: model mengisi
// table_variant="bh_activeuser" untuk metric 2G, /ask menolaknya dengan benar,
// tapi eval melaporkannya sebagai intent yang sukses. Gate yang tidak bisa
// diukur adalah gate yang diam-diam bisa hilang.
//
// Menangani DUA jalan masuk:
//
//  1. Model MENGISI varian yang tidak ada untuk teknologi itu.
//  2. Model TIDAK mengisi varian padahal pertanyaannya menyebut busy hour —
//     hasilnya intent yang terlihat sah dan dirender dari tabel daily, tanpa
//     satu pun tanda bahwa busy hour-nya diabaikan.
//
// Mengembalikan pesan klarifikasi, atau "" kalau tidak ada masalah.
func DetectVarianTidakTersedia(question string, intent QueryIntent, cat *catalog.Catalog) string {
	varian := intent.TableVariant
	if varian == "" || varian == "daily" {
		// Jalan masuk #2: pertanyaannya minta busy hour tapi field-nya kosong.
		if !busyHourPattern.MatchString(question) {
			return ""
		}
		varian = "bh_activeuser"
	}

	// Teknologi ditentukan METRIC yang dipilih, sama seperti di seluruh sistem.
	kurang := make(map[string]bool)
	adaYangDidukung := false
	for _, id := range intent.Metrics {
		m, ok := cat.MetricByID(id)
		if !ok {
			continue
		}
		if _, ada := cat.TableForVariant(m.Table, varian); ada {
			adaYangDidukung = true
			continue
		}
		if t, ok := cat.TableByID(m.Table); ok && t.Tech != "" {
			kurang[t.Tech] = true
		}
	}
	if len(kurang) == 0 {
		return ""
	}

	// SEBAGIAN teknologi punya varian ini: JANGAN gagalkan seluruh pertanyaan.
	// "payload 2G, 4G, 5G di busy hour" tetap dijawab untuk 4G dan 5G; cabang
	// 2G-nya dijatuhkan renderer beserta peringatan yang menyebut alasannya.
	//
	// Keputusan user 2026-08-04, merevisi keputusan sebelumnya yang menolak
	// seluruh query. Klarifikasi disimpan HANYA untuk kasus tidak ada satu pun
	// teknologi yang bisa dijawab — di situ memang tidak ada yang bisa
	// dikembalikan selain pertanyaan balik.
	if adaYangDidukung {
		return ""
	}

	techs := make([]string, 0, len(kurang))
	for t := range kurang {
		techs = append(techs, t)
	}
	sort.Strings(techs)
	daftar := strings.Join(techs, " dan ")

	if varian == "bh_activeuser" {
		return fmt.Sprintf(
			"Busy hour tidak tersedia untuk %s — hanya untuk 4G dan 5G. "+
				"Mau dilanjutkan dengan data harian %s, atau busy hour untuk 4G/5G?",
			daftar, daftar)
	}
	return fmt.Sprintf(
		"Varian data %q tidak tersedia untuk %s. Mau dilanjutkan dengan data harian?",
		varian, daftar)
}

func DetectTechGaps(question string, intent QueryIntent, cat *catalog.Catalog) []string {
	q := strings.ToLower(question)

	requested := make([]string, 0, len(techPatterns))
	for _, tp := range techPatterns {
		if tp.re.MatchString(q) {
			requested = append(requested, tp.tech)
		}
	}
	if len(requested) == 0 {
		return nil
	}

	covered := make(map[string]bool, len(techPatterns))
	families := make(map[string]bool, len(intent.Metrics))
	for _, id := range intent.Metrics {
		m, ok := cat.MetricByID(id)
		if !ok {
			continue
		}
		if t, ok := cat.TableByID(m.Table); ok && t.Tech != "" {
			covered[t.Tech] = true
		}
		if m.Family != "" {
			families[m.Family] = true
		}
	}
	// Tidak ada metric yang bisa ditentukan teknologinya — tidak ada dasar
	// untuk menyimpulkan apa pun. Diam lebih baik daripada peringatan asal.
	if len(covered) == 0 {
		return nil
	}

	var warnings []string
	for _, tech := range requested {
		if covered[tech] {
			continue
		}
		if alt := familyMetricForTech(families, tech, cat); alt != "" {
			warnings = append(warnings, fmt.Sprintf(
				"Pertanyaan menyebut %s, tapi tidak ada metric %s yang terpilih. "+
					"Padanannya di katalog: %s — tambahkan lewat \"Ubah yang saya tangkap\" kalau memang itu maksudnya.",
				tech, tech, alt))
			continue
		}
		warnings = append(warnings, fmt.Sprintf(
			"Pertanyaan menyebut %s, tapi metric yang diminta tidak punya padanan %s di katalog. "+
				"Hasil di bawah TIDAK mencakup %s.", tech, tech, tech))
	}
	return warnings
}

// familyMetricForTech mencari metric dengan family yang sama untuk teknologi
// yang diminta. Kosong kalau padanannya memang tidak ada.
//
// ID diurutkan supaya saran yang sama selalu muncul untuk masukan yang sama —
// iterasi map di Go acak, dan peringatan yang berubah-ubah antar request
// terbaca seperti kerusakan.
func familyMetricForTech(families map[string]bool, tech string, cat *catalog.Catalog) string {
	if len(families) == 0 {
		return ""
	}

	ids := make([]string, 0, len(cat.Metrics))
	for id := range cat.Metrics {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	for _, id := range ids {
		m := cat.Metrics[id]
		if m.Family == "" || !families[m.Family] {
			continue
		}
		if t, ok := cat.TableByID(m.Table); ok && t.Tech == tech {
			return id
		}
	}
	return ""
}

// unionPreserveOrder menggabungkan b ke a tanpa duplikat, urutan a dipertahankan.
func unionPreserveOrder(a, b []string) []string {
	seen := make(map[string]struct{}, len(a)+len(b))
	out := make([]string, 0, len(a)+len(b))
	for _, s := range append(append([]string{}, a...), b...) {
		if s == "" {
			continue
		}
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

// buildSystemPrompt returns the system prompt for the LLM planner.
//
// HANYA bergantung pada tanggal — TIDAK pada intent sebelumnya. Isinya wajib
// sama persis antar request dalam satu hari supaya prefix KV cache di server
// inference tetap terpakai; konteks refinement ikut di pesan user lewat
// buildPriorContext. Jangan menyelipkan apa pun yang berubah per request ke
// sini: satu byte berbeda membatalkan seluruh cache dan menambah ~16 detik
// prefill pada setiap pertanyaan lanjutan.
func buildSystemPrompt(now time.Time) string {
	today := now.Format("2006-01-02")

	var sb strings.Builder
	fmt.Fprintf(&sb, `Kamu menerjemahkan pertanyaan KPI network telco menjadi JSON terstruktur.

TODAY: %s

ATURAN WAJIB:
1. HANYA keluarkan JSON sesuai schema. TIDAK ada teks lain.
2. metrics: array metric ID. HARUS dari enum yang diberikan. JANGAN mengarang.
3. dimensions: array dimension ID. Kosongkan [] kalau tidak ada pengelompokan.
4. time_grain: "day", "week", atau "month". Default "day".
5. date_from / date_to: format YYYY-MM-DD.
   Untuk tanggal relatif, keluarkan token dan biarkan sistem yang menghitung:
   @today, @today-<N>d, @week_start, @last_week_start, @last_week_end,
   @month_start, @last_month_start, @last_month_end
   JANGAN menghitung tanggal sendiri.
6. filters: {field, operator, values}. field HARUS dari enum filter.
7. order_by: array {field, dir}. field HARUS dari enum. Kosongkan [] kalau tidak diminta.
8. limit: integer. Kosongkan/0 untuk default.
9. Kalau pertanyaan ambigu atau metric yang diminta tidak ada di enum, isi
   clarification_needed dengan pertanyaan balik yang spesifik. JANGAN menebak.

TEKNOLOGI (2G / 4G / 5G) — BACA BAIK-BAIK:
A. Teknologi ditentukan oleh METRIC yang dipilih, bukan oleh filter.
   Akhiran ID metric menyatakan teknologinya:
     berakhiran "_2g"  -> 2G   (contoh: tch_availability_2g)
     berakhiran "_5g"  -> 5G   (contoh: payload_mbyte_5g)
     TANPA akhiran     -> 4G   (contoh: payload_mbyte, cell_availability)
B. Kalau pertanyaan menyebut "2g"/"4g"/"5g"/"lte"/"nr"/"gsm", PILIH metric
   dengan akhiran yang cocok. "payload 5g" -> payload_mbyte_5g, BUKAN
   payload_mbyte. "payload 4g" -> payload_mbyte, BUKAN payload_mbyte_5g.
C. JANGAN PERNAH memakai filter untuk menyatakan teknologi. Khususnya JANGAN
   menulis {"field":"band","values":["4G"]} atau {"field":"tech","values":["4G"]}
   hanya karena pertanyaan menyebut 4G. Kolom band berisi nilai seperti
   "LTE1800", "NR2300", "GSM900" — BUKAN "2G"/"4G"/"5G".
D. PERBANDINGAN LINTAS TEKNOLOGI BOLEH. Kalau user minta membandingkan
   (mis. "bandingkan payload 2G dan 4G", "payload semua teknologi"), sebutkan
   metric dari SETIAP teknologi yang diminta sekaligus:
     ["payload_mbyte_2g","payload_mbyte"]
   Sistem menggabungkannya sendiri dan menambahkan kolom penanda teknologi.
   JANGAN memilih salah satu diam-diam.
   Ini HANYA untuk pertanyaan yang memang membandingkan. Pertanyaan biasa yang
   menyebut satu teknologi tetap satu teknologi saja.
E. Kalau metric yang diminta tidak ada untuk teknologi itu, katakan lewat
   clarification_needed. JANGAN mengambil metric teknologi lain yang namanya
   mirip.
F. SETIAP ID metric hanya boleh muncul SEKALI di array metrics. Kalau user
   minta satu KPI untuk beberapa teknologi, pakai ID yang BERBEDA untuk tiap
   teknologi — JANGAN mengulang ID yang sama.
   Contoh SALAH: ["cssr","cssr","cssr"] untuk "cssr 2g 4g 5g".
   Kalau KPI itu tidak punya ID terpisah untuk sebuah teknologi, jangan
   mengulang — sebutkan yang ada saja, dan pakai clarification_needed untuk
   memberi tahu teknologi mana yang belum punya KPI itu.

NILAI FILTER — bedakan MENYALIN dari MENEBAK:
L. Kalau pertanyaan MENYEBUT nilainya secara harfiah (kode site, nama cell,
   nama region), SALIN PERSIS nilai itu ke values. Itu bukan mengarang —
   nilainya datang dari user, jadi WAJIB dipasang.
   "untuk site AMB002"        -> {"field":"site_id","operator":"in","values":["AMB002"]}
   "site id UPD012, UPD001"   -> {"field":"site_id","operator":"in","values":["UPD012","UPD001"]}
   "di region PUMA"           -> {"field":"region","operator":"in","values":["PUMA"]}
M. Yang DILARANG adalah menebak nilai yang TIDAK disebut pertanyaan. Kalau user
   cuma bilang "site yang bermasalah" atau "region tertentu", jangan mengarang
   kodenya — lebih baik tidak memasang filter itu.
N. Menghilangkan filter yang nilainya SUDAH diberikan user adalah kesalahan
   besar: query jadi mengembalikan SELURUH jaringan, dan angkanya terlihat
   wajar sehingga salahnya tidak ketahuan.

table_variant — HANYA diisi kalau pertanyaan memang memintanya:
G. JANGAN keluarkan field table_variant untuk pertanyaan biasa. Tidak menulis
   field ini berarti data harian, dan itu yang benar untuk hampir semua
   pertanyaan.
H. "per jam", "hourly", "jam-jaman", "meas_hourly" -> "hourly".
   Untuk hourly, time_grain juga "hour".
   time_grain "hour" HANYA boleh dipakai bersama table_variant "hourly".
I. "busy hour", "jam sibuk", "bh" -> "bh_activeuser". time_grain TETAP "day" —
   satu baris per cell per hari, yaitu jam sibuknya. JANGAN pakai "hour".
J. Busy hour HANYA ada untuk 4G dan 5G. Kalau pertanyaan meminta busy hour
   untuk 2G, isi clarification_needed dan JANGAN mengeluarkan metric 2G seolah
   itu busy hour.
K. Rentang tanggal untuk hourly WAJIB pendek — maksimal 2 hari. Kalau
   pertanyaan meminta "per jam" untuk rentang panjang, isi
   clarification_needed dan minta rentang dipersempit.

CONTOH:

Q: "CSSR per site region PUMA desember 2023"
A: {"metrics":["cssr"],"dimensions":["site"],"time_grain":"day","date_from":"2023-12-01","date_to":"2023-12-31","filters":[{"field":"region","operator":"in","values":["PUMA"]}]}

Q: "CSSR sama payload per site di region PUMA, Desember 2023"
A: {"metrics":["cssr","payload_mbyte"],"dimensions":["site"],"time_grain":"day","date_from":"2023-12-01","date_to":"2023-12-31","filters":[{"field":"region","operator":"in","values":["PUMA"]}]}

Q: "payload per site minggu lalu"
A: {"metrics":["payload_mbyte"],"dimensions":["site"],"time_grain":"day","date_from":"@last_week_start","date_to":"@last_week_end","filters":[]}

Q: "CSSR per region 3 bulan terakhir, monthly"
A: {"metrics":["cssr"],"dimensions":["region"],"time_grain":"month","date_from":"@today-90d","date_to":"@today","filters":[]}

Q: "throughput per site Desember 2023"
A: {"metrics":[],"dimensions":["site"],"time_grain":"day","date_from":"2023-12-01","date_to":"2023-12-31","filters":[],"clarification_needed":"Throughput yang mana — user atau cell? Downlink atau uplink?"}

Q: "payload per jam di site AMB002 kemarin"
A: {"metrics":["payload_mbyte"],"dimensions":["site"],"table_variant":"hourly","time_grain":"hour","date_from":"@today-1d","date_to":"@today-1d","filters":[{"field":"site_id","operator":"in","values":["AMB002"]}]}

Q: "cssr busy hour per site Desember 2023"
A: {"metrics":["cssr"],"dimensions":["site"],"table_variant":"bh_activeuser","time_grain":"day","date_from":"2023-12-01","date_to":"2023-12-31","filters":[]}

Q: "payload per jam per cell untuk site UPD012, UPD001 hari ini"
A: {"metrics":["payload_mbyte"],"dimensions":["cell"],"table_variant":"hourly","time_grain":"hour","date_from":"@today","date_to":"@today","filters":[{"field":"site_id","operator":"in","values":["UPD012","UPD001"]}]}

Q: "payload 2g busy hour per site Juni 2026"
A: {"metrics":[],"dimensions":["site"],"time_grain":"day","date_from":"2026-06-01","date_to":"2026-06-30","filters":[],"clarification_needed":"Busy hour hanya tersedia untuk 4G dan 5G, tidak untuk 2G. Mau dilanjutkan dengan payload 2G harian, atau payload busy hour 4G/5G?"}
`, today)

	// Intent sebelumnya SENGAJA TIDAK ditempel di sini — lihat buildPriorContext.

	return sb.String()
}

// buildPriorContext menyusun konteks refinement untuk DITARUH DI PESAN USER,
// bukan di system prompt.
//
// KENAPA POSISINYA PENTING — INI SOAL LATENCY, BUKAN GAYA:
//
// LM Studio menyimpan KV cache berdasarkan PREFIX prompt. System prompt kita
// ~1300 token dan isinya sama persis di setiap request, jadi normalnya prefill
// hampir gratis: terukur 0.3-0.4 detik untuk pertanyaan berturut-turut.
//
// Dulu intent sebelumnya ditempel ke ujung SYSTEM prompt. Akibatnya system
// prompt berubah di SETIAP pertanyaan lanjutan, prefix cache batal, dan seluruh
// 1490 token diproses ulang dari nol. Terukur: pertanyaan pertama 3.6 detik,
// pertanyaan lanjutan 20 detik — untuk kerja model yang sama-sama ~80 token.
//
// Dengan konteks dipindah ke pesan user, prefix system tetap identik dan yang
// perlu di-prefill hanya pesan user yang memang baru.
func buildPriorContext(prior *QueryIntent) string {
	if prior == nil {
		return ""
	}
	priorJSON, err := json.Marshal(prior)
	if err != nil {
		return ""
	}

	return fmt.Sprintf(`KONTEKS — INTENT SEBELUMNYA:
%s

Pertanyaan di bawah adalah PERUBAHAN atas intent di atas.
Keluarkan intent LENGKAP hasil penerapan perubahan, bukan hanya bagian yang berubah.
Field yang tidak disinggung pertanyaan HARUS disalin apa adanya dari intent sebelumnya.

Contoh: kalau intent sebelumnya grain "day" dimensions ["site"], lalu pertanyaannya
"sama tapi weekly", jawabannya menyalin semua field dan hanya mengganti
time_grain jadi "week".

PERTANYAAN:
`, string(priorJSON))
}

// resolveDates mengubah token tanggal relatif menjadi tanggal konkret.
//
// LLM buruk soal aritmetika kalender, jadi semua perhitungan dilakukan di sini.
// Hasilnya divalidasi ketat: `pattern` di JSON Schema TIDAK bisa diandalkan
// karena constrained decoding LM Studio lewat grammar GBNF.
func resolveDates(intent *QueryIntent, now time.Time) error {
	today := now.Truncate(24 * time.Hour)

	from, err := resolveToken(intent.DateFrom, today)
	if err != nil {
		return fmt.Errorf("date_from: %w", err)
	}
	to, err := resolveToken(intent.DateTo, today)
	if err != nil {
		return fmt.Errorf("date_to: %w", err)
	}

	intent.DateFrom, intent.DateTo = from, to

	if from != "" && to != "" && from > to {
		// Perbandingan string aman untuk format YYYY-MM-DD.
		intent.DateFrom, intent.DateTo = to, from
	}
	return nil
}

// startOfWeek mengembalikan hari Senin dari minggu yang memuat t.
//
// Postgres date_trunc('week', ...) memakai minggu yang dimulai SENIN. Kalau di
// sini dipakai Minggu, label periode dan rentang filter jadi bergeser satu hari.
func startOfWeek(t time.Time) time.Time {
	offset := (int(t.Weekday()) + 6) % 7 // Senin=0, Minggu=6
	return t.AddDate(0, 0, -offset)
}

// resolveToken converts a date token into YYYY-MM-DD format.
func resolveToken(token string, today time.Time) (string, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return "", nil
	}

	const layout = "2006-01-02"

	if !strings.HasPrefix(token, "@") {
		// Harus sudah berupa tanggal konkret — divalidasi, bukan diteruskan
		// begitu saja. Sebelumnya token apa pun lolos ke SQL dan baru meledak
		// di Postgres dengan pesan yang tidak membantu.
		if _, err := time.Parse(layout, token); err != nil {
			return "", fmt.Errorf("format tanggal %q tidak valid, harus YYYY-MM-DD", token)
		}
		return token, nil
	}

	if rest, ok := strings.CutPrefix(token, "@today-"); ok {
		days := 0
		if _, err := fmt.Sscanf(strings.TrimSuffix(rest, "d"), "%d", &days); err != nil {
			return "", fmt.Errorf("token %q tidak bisa dibaca", token)
		}
		return today.AddDate(0, 0, -days).Format(layout), nil
	}

	weekStart := startOfWeek(today)
	monthStart := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC)

	switch token {
	case "@today":
		return today.Format(layout), nil
	case "@week_start":
		return weekStart.Format(layout), nil
	case "@last_week_start":
		return weekStart.AddDate(0, 0, -7).Format(layout), nil
	case "@last_week_end":
		return weekStart.AddDate(0, 0, -1).Format(layout), nil
	case "@month_start":
		return monthStart.Format(layout), nil
	case "@last_month_start":
		return monthStart.AddDate(0, -1, 0).Format(layout), nil
	case "@last_month_end":
		return monthStart.AddDate(0, 0, -1).Format(layout), nil
	default:
		return "", fmt.Errorf("token tanggal %q tidak dikenal", token)
	}
}

// ValidateIntent memastikan SETIAP field intent yang nanti masuk ke SQL sudah
// ada di catalog (allowlist).
//
// Ini satu-satunya gerbang sebelum renderer. Endpoint /render dan /execute
// menerima intent langsung dari klien, jadi validasi di sini tidak boleh
// menganggap intent berasal dari LLM yang sudah dibatasi enum.
func ValidateIntent(intent QueryIntent, cat *catalog.Catalog) error {
	if len(intent.Metrics) == 0 {
		return fmt.Errorf("metrics kosong — minimal satu metric diperlukan")
	}

	seenMetric := make(map[string]struct{}, len(intent.Metrics))
	for _, id := range intent.Metrics {
		if _, ok := cat.MetricByID(id); !ok {
			return fmt.Errorf("metric %q tidak ada di catalog", id)
		}
		if _, dup := seenMetric[id]; dup {
			return fmt.Errorf("metric %q disebut lebih dari sekali", id)
		}
		seenMetric[id] = struct{}{}
	}

	for _, id := range intent.Dimensions {
		dim, ok := cat.DimensionByID(id)
		if !ok {
			return fmt.Errorf("dimension %q tidak ada di catalog", id)
		}
		if dim.SelectableOnly {
			return fmt.Errorf("dimension %q hanya bisa ikut sebagai companion, bukan grouping utama", id)
		}
	}

	for _, f := range intent.Filters {
		filterDef, ok := cat.FilterByID(f.Field)
		if !ok {
			return fmt.Errorf("filter field %q tidak ada di catalog", f.Field)
		}
		if !containsString(filterDef.Operators, f.Operator) {
			return fmt.Errorf("operator %q tidak diizinkan untuk filter %q (yang boleh: %v)",
				f.Operator, f.Field, filterDef.Operators)
		}
		if len(f.Values) == 0 {
			return fmt.Errorf("filter %q tidak punya nilai", f.Field)
		}
	}

	// Varian tabel. Kosong = daily.
	switch intent.TableVariant {
	case "", "daily", "hourly", "bh_activeuser":
		// valid
	default:
		return fmt.Errorf("table_variant %q tidak valid (daily/hourly/bh_activeuser)", intent.TableVariant)
	}

	switch intent.TimeGrain {
	case "day", "week", "month":
		// valid di varian mana pun yang mendeklarasikannya di tables.yaml
	case "hour":
		// Grain hour HANYA ada di varian hourly.
		//
		// Ditolak di sini, bukan dibiarkan sampai renderer, supaya pesannya
		// menyebut penyebabnya. Tabel daily tidak punya kolom jam sama sekali;
		// bh_activeuser punya kolom `datetime` TAPI isinya NULL (diverifikasi
		// 2026-08-04), jadi grain hour di sana menghasilkan satu grup NULL
		// tanpa error — persis kegagalan diam-diam yang harus dicegah.
		if intent.TableVariant != "hourly" {
			v := intent.TableVariant
			if v == "" {
				v = "daily"
			}
			return fmt.Errorf("time_grain \"hour\" hanya berlaku untuk table_variant \"hourly\" (dapat %q)", v)
		}
	default:
		return fmt.Errorf("time_grain %q tidak valid (harus hour/day/week/month)", intent.TimeGrain)
	}

	// Rentang tanggal WAJIB. Renderer selalu menghasilkan `WHERE <time_column>
	// BETWEEN $1 AND $2`, jadi tanggal kosong bukan "belum diisi" melainkan SQL
	// yang tidak mungkin dijalankan.
	//
	// Sebelumnya tidak dicek di sini: schema mewajibkan field-nya ada, tapi
	// string kosong tetap lolos `type: string`, dan resolveToken("") diam-diam
	// mengembalikan "". Akibatnya intent tanpa tanggal lolos sampai guard dan
	// meledak sebagai `parsing time "" as "2006-01-02"` — pesan Go mentah, di
	// lapisan yang salah, 90 detik setelah user menekan kirim.
	//
	// Dengan dicek di sini, planner melakukan retry dengan pesan ini
	// disuntikkan balik; kalau masih kosong, user menerima pertanyaan balik
	// yang jelas (P5) alih-alih error.
	for _, d := range []struct{ name, value string }{
		{"date_from", intent.DateFrom},
		{"date_to", intent.DateTo},
	} {
		if strings.TrimSpace(d.value) == "" {
			return fmt.Errorf("%s kosong — periode yang diminta harus jelas (mis. \"Desember 2023\", \"minggu lalu\")", d.name)
		}
		if _, err := time.Parse("2006-01-02", d.value); err != nil {
			return fmt.Errorf("%s %q bukan tanggal YYYY-MM-DD yang valid", d.name, d.value)
		}
	}

	// order_by.field ikut masuk ke string SQL sebagai identifier, jadi WAJIB
	// dibatasi allowlist. Tanpa ini, klien bisa menyuntikkan ekspresi arbitrer
	// lewat /render atau /execute tanpa melewati LLM sama sekali.
	for _, ob := range intent.OrderBy {
		if !isOrderableField(ob.Field, intent, cat) {
			return fmt.Errorf(
				"order_by field %q tidak valid — harus salah satu metric/dimension yang diminta, atau kolom periode",
				ob.Field)
		}
		if ob.Dir != "" && ob.Dir != "asc" && ob.Dir != "desc" {
			return fmt.Errorf("order_by dir %q tidak valid (harus asc/desc)", ob.Dir)
		}
	}

	if intent.Limit < 0 {
		return fmt.Errorf("limit tidak boleh negatif")
	}

	return nil
}

// isOrderableField melaporkan apakah field boleh dipakai di ORDER BY.
// Yang diizinkan hanya: kolom periode, metric yang diminta, dimensi yang
// diminta (termasuk companion-nya).
func isOrderableField(field string, intent QueryIntent, cat *catalog.Catalog) bool {
	if field == "date" || field == "period" {
		return true
	}
	for _, id := range intent.Metrics {
		if id == field {
			return true
		}
	}
	for _, id := range intent.Dimensions {
		if id == field {
			return true
		}
		if dim, ok := cat.DimensionByID(id); ok {
			for _, comp := range dim.Companions {
				if comp == field {
					return true
				}
			}
		}
	}
	return false
}

func containsString(haystack []string, needle string) bool {
	for _, s := range haystack {
		if s == needle {
			return true
		}
	}
	return false
}
