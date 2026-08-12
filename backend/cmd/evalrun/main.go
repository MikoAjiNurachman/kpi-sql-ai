// cmd/evalrun — Eval harness untuk M6.
//
// Membaca eval/gold.yaml (20 kasus), menjalankan setiap pertanyaan melalui
// planner, lalu membandingkan intent hasil vs yang diharapkan.
//
// Penggunaan:
//
//	# Jalankan semua kasus
//	go run ./cmd/evalrun
//
//	# Jalankan subset saja (induk context_of tetap dijalankan sebagai
//	# prasyarat, tapi TIDAK ikut dinilai)
//	go run ./cmd/evalrun -case g001,g002,g003
//
//	# Tulis output ke file (bisa di-diff antar run)
//	go run ./cmd/evalrun -out eval/results-2026-07-29.json
//
// Tiga hal yang menentukan apakah angka dari harness ini boleh dipercaya:
//
//  1. Metric IKUT menentukan pass/fail (exact set match). Kesalahan pemilihan
//     KPI adalah failure mode yang paling ingin diukur; kalau metric tidak
//     dinilai, harness buta persis di tempat yang penting.
//  2. Setiap kasus dijalankan TEPAT SEKALI (memoisasi), dan latency diukur
//     hanya di sekitar panggilan planner-nya sendiri — tidak termasuk latency
//     induk `context_of`.
//  3. Ekspektasi kasus turunan diwarisi dari GOLD FILE induknya, bukan dari
//     intent aktual induk. Kalau diwarisi dari yang aktual, kesalahan induk
//     ikut diwariskan jadi "benar" dan g002-g004 berubah jadi ukuran
//     konsistensi, bukan kebenaran.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
	"kpi-sql-ai/backend/internal/catalog"
	"kpi-sql-ai/backend/internal/llm"
	"kpi-sql-ai/backend/internal/planner"
)

// ── Gold case structure (mirip eval/gold.yaml) ────────────────────────────

type FilterExpect struct {
	Field    string   `yaml:"field" json:"field"`
	Operator string   `yaml:"operator" json:"operator"`
	Values   []string `yaml:"values" json:"values"`
}

type OrderByExpect struct {
	Field string `yaml:"field" json:"field"`
	Dir   string `yaml:"dir" json:"dir"`
}

type Expect struct {
	Metrics []string `yaml:"metrics" json:"metrics,omitempty"`

	// Dimensions dan DimensionsAnyOf saling eksklusif. DimensionsAnyOf dipakai
	// untuk kasus yang punya lebih dari satu jawaban benar (g020: grouping ke
	// level terhalus sudah mencakup level di atasnya). Loader menolak kalau
	// keduanya diisi — supaya tidak ada ambiguitas diam-diam soal mana yang
	// dipakai.
	Dimensions      []string   `yaml:"dimensions" json:"dimensions,omitempty"`
	DimensionsAnyOf [][]string `yaml:"dimensions_any_of" json:"dimensions_any_of,omitempty"`

	// TableVariant: "" berarti gold TIDAK menilai varian (perilaku sama seperti
	// order_by/limit). Kasus yang memang menguji varian harus menulisnya
	// eksplisit — termasuk "daily".
	TableVariant string `yaml:"table_variant" json:"table_variant,omitempty"`

	TimeGrain string          `yaml:"time_grain" json:"time_grain,omitempty"`
	DateFrom  string          `yaml:"date_from" json:"date_from,omitempty"`
	DateTo    string          `yaml:"date_to" json:"date_to,omitempty"`
	Filters   []FilterExpect  `yaml:"filters" json:"filters,omitempty"`
	OrderBy   []OrderByExpect `yaml:"order_by" json:"order_by,omitempty"`
	Limit     int             `yaml:"limit" json:"limit,omitempty"`
}

type GoldCase struct {
	ID                    string   `yaml:"id"`
	Question              string   `yaml:"question"`
	ContextOf             string   `yaml:"context_of"`
	Expect                *Expect  `yaml:"expect"`
	ClarificationExpected bool     `yaml:"expect_clarification"`
	UnmappedExpected      []string `yaml:"expect_unmapped"`
	ErrorExpected         string   `yaml:"expect_error"`
	SuggestionsExpected   []string `yaml:"expect_suggestions"`
	EvalDate              string   `yaml:"eval_date"`
	Notes                 string   `yaml:"notes"`
}

type GoldFile struct {
	Cases []GoldCase `yaml:"cases"`
}

// ── Result structure ──────────────────────────────────────────────────────

// CaseResult sengaja TIDAK memakai `omitempty` pada field boolean dan skor.
// `omitempty` menghilangkan `false` dan `0` dari JSON, yang persis nilai yang
// paling ingin dilihat saat membaca hasil eval.
type CaseResult struct {
	ID       string `json:"id"`
	Question string `json:"question"`
	Status   string `json:"status"` // pass, fail, error

	// Scored=false untuk kasus yang memang tidak punya expect (clarification,
	// expect_error). Kasus ini tetap masuk pass/fail, tapi tidak boleh ikut
	// menghitung rata-rata metric/dimensi/tanggal.
	Scored bool `json:"scored"`

	Clarification string   `json:"clarification,omitempty"`
	Unmapped      []string `json:"unmapped,omitempty"`
	Suggestions   []string `json:"suggestions,omitempty"`

	ActualIntent   *planner.QueryIntent `json:"actual_intent,omitempty"`
	ExpectedIntent *Expect              `json:"expected_intent,omitempty"` // sesudah warisan context_of

	MetricMatch     bool    `json:"metric_match"`
	MetricPrecision float64 `json:"metric_precision"`
	MetricRecall    float64 `json:"metric_recall"`
	MetricF1        float64 `json:"metric_f1"`
	DimMatch        bool    `json:"dim_match"`
	VariantMatch    bool    `json:"variant_match"`
	GrainMatch      bool    `json:"grain_match"`
	DateFromMatch   bool    `json:"date_from_match"`
	DateToMatch     bool    `json:"date_to_match"`
	DateMatch       bool    `json:"date_match"`
	FilterMatch     bool    `json:"filter_match"`
	OrderMatch      bool    `json:"order_match"`
	LimitMatch      bool    `json:"limit_match"`

	LatencyMs float64 `json:"latency_ms"`
	Error     string  `json:"error,omitempty"`
}

type EvalReport struct {
	Timestamp string       `json:"timestamp"`
	Config    RunConfig    `json:"config"`
	Cases     []CaseResult `json:"cases"`
	Summary   Summary      `json:"summary"`
}

// RunConfig ikut ditulis ke file hasil. Tanpa ini, dua file hasil dengan angka
// berbeda tidak bisa dijelaskan — model dan status embedding adalah dua sebab
// paling sering.
type RunConfig struct {
	Model          string `json:"model"`
	BaseURL        string `json:"base_url"`
	EmbedModel     string `json:"embed_model"`
	EmbedCachePath string `json:"embed_cache_path"`
	EmbedCacheHit  bool   `json:"embed_cache_exists"`
	DisableThink   bool   `json:"disable_thinking"`
	TimeoutSec     int    `json:"timeout_sec"`
}

// Summary — semua field bernama *Pct/*Avg disimpan dalam SATUAN PERSEN (0-100),
// tidak dalam pecahan. Dicetak apa adanya, tanpa dikali 100 lagi.
type Summary struct {
	Total  int `json:"total"`
	Passed int `json:"passed"`
	Failed int `json:"failed"`

	// Scored = jumlah kasus yang punya expect. Jadi penyebut untuk semua
	// rata-rata di bawah. Kasus clarification/error tidak punya metric untuk
	// dinilai, jadi memasukkannya ke penyebut cuma menurunkan angka tanpa arti.
	Scored int `json:"scored_cases"`

	IntentExactPct  float64 `json:"intent_exact_pct"` // penyebut: Total
	MetricExactPct  float64 `json:"metric_exact_pct"`
	MetricF1Avg     float64 `json:"metric_f1_avg"`
	MetricPrecAvg   float64 `json:"metric_precision_avg"`
	MetricRecallAvg float64 `json:"metric_recall_avg"`
	DimMatchPct     float64 `json:"dim_match_pct"`
	GrainAccPct     float64 `json:"grain_accuracy_pct"`
	DateMatchPct    float64 `json:"date_match_pct"`
	FilterMatchPct  float64 `json:"filter_match_pct"`

	P50Ms float64 `json:"p50_ms"`
	P95Ms float64 `json:"p95_ms"`
}

// ── Main ───────────────────────────────────────────────────────────────────

func main() {
	log.SetFlags(0)

	goldFile := flag.String("gold", "eval/gold.yaml", "Path ke gold.yaml")
	outFile := flag.String("out", "", "Tulis hasil JSON ke file (opsional)")
	caseFilter := flag.String("case", "", "Jalankan kasus tertentu: g001,g002 atau kosongkan untuk semua")
	flag.Parse()

	// 1. Load catalog.
	catDir := os.Getenv("CATALOG_DIR")
	if catDir == "" {
		catDir = "catalog"
	}
	cat, err := catalog.Load(catDir)
	if err != nil {
		log.Fatalf("load catalog: %v", err)
	}

	// 2. LLM client. Default disamakan dengan cmd/server — kalau eval memakai
	//    konfigurasi berbeda dari server, angkanya tidak mengukur apa pun yang
	//    dipakai orang.
	timeoutSec := 300
	if v := os.Getenv("LLM_TIMEOUT_SEC"); v != "" {
		n, err := parseInt(v)
		if err != nil || n <= 0 {
			log.Fatalf("LLM_TIMEOUT_SEC %q tidak valid", v)
		}
		timeoutSec = n
	}

	// max_tokens mencakup reasoning_content, bukan cuma jawaban. Model
	// reasoning menghabiskan ratusan token sebelum karakter JSON pertama
	// keluar — pada 2048 jatahnya habis di tengah jalan dan `content` balik
	// kosong. Diukur di LM Studio: prompt 45 token saja sudah memakai 686
	// token reasoning.
	maxTokens := 8192
	if v := os.Getenv("LLM_MAX_TOKENS"); v != "" {
		n, err := parseInt(v)
		if err != nil || n <= 0 {
			log.Fatalf("LLM_MAX_TOKENS %q tidak valid", v)
		}
		maxTokens = n
	}
	llmCfg := llm.Config{
		BaseURL:        getEnvDefault("LLM_BASE_URL", "http://127.0.0.1:1234/v1"),
		Model:          getEnvDefault("LLM_MODEL", "qwen3.6-35b-a3b"),
		StructuredMode: llm.StructuredMode(getEnvDefault("LLM_STRUCTURED_MODE", "response_format")),
		// 0 supaya eval bisa DIBANDINGKAN antar run. Lihat catatan di
		// cmd/server/main.go: pada 0.1 config identik memberi 73.1% lalu
		// 76.9%, dan gold set kehilangan gunanya sebagai alat ukur.
		Temperature:     0,
		MaxTokens:       maxTokens,
		Timeout:         time.Duration(timeoutSec) * time.Second,
		DisableThinking: getEnvDefault("LLM_DISABLE_THINKING", "false") == "true",
		// Wajib ikut dibaca di sini, kalau tidak eval tidak bisa dipakai untuk
		// MENGUKUR dampak knob ini — dan pertanyaan latency-vs-akurasi cuma bisa
		// dijawab dari gold set, bukan dari perasaan.
		ReasoningEffort: getEnvDefault("LLM_REASONING_EFFORT", ""),
		EmbedBaseURL:    getEnvDefault("EMBED_BASE_URL", "http://127.0.0.1:1234/v1"),
		EmbedModel:      getEnvDefault("EMBED_MODEL", "text-embedding-bge-m3"),
	}
	llmClient, err := llm.New(llmCfg)
	if err != nil {
		log.Fatalf("init LLM client: %v", err)
	}

	// Cache embedding HARUS sama dengan yang dipakai server. Sebelumnya evalrun
	// mengoper "" — cache tidak pernah dibaca, tidak pernah ditulis, dan
	// embedding seluruh katalog dibangun ulang tiap kasus.
	cacheDir := getEnvDefault("EMBED_CACHE_DIR", filepath.Join(catDir, ".embeddings"))
	cachePath := filepath.Join(cacheDir, "embeddings.json")
	_, cacheStatErr := os.Stat(cachePath)

	cfg := RunConfig{
		Model:          llmCfg.Model,
		BaseURL:        llmCfg.BaseURL,
		EmbedModel:     llmCfg.EmbedModel,
		EmbedCachePath: cachePath,
		EmbedCacheHit:  cacheStatErr == nil,
		DisableThink:   llmCfg.DisableThinking,
		TimeoutSec:     timeoutSec,
	}

	// 3. Load gold cases.
	goldCases, err := loadGold(*goldFile)
	if err != nil {
		log.Fatalf("load gold: %v", err)
	}

	selected := goldCases
	if *caseFilter != "" {
		selected = filterCases(goldCases, *caseFilter)
		if len(selected) == 0 {
			log.Fatalf("tidak ada kasus yang cocok dengan filter: %s", *caseFilter)
		}
	}

	log.Printf("model=%s embed=%s cache_ada=%v timeout=%ds",
		cfg.Model, cfg.EmbedModel, cfg.EmbedCacheHit, timeoutSec)
	log.Printf("menjalankan %d kasus dari %s", len(selected), *goldFile)

	// 4. Jalankan eval.
	report := runEval(context.Background(), cat, llmClient, cachePath, goldCases, selected, cfg)

	// 5. Tampilkan ringkasan.
	printSummary(report)

	// 6. Tulis file output jika diminta.
	if *outFile != "" {
		if dir := filepath.Dir(*outFile); dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				log.Fatalf("buat direktori output: %v", err)
			}
		}
		data, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			log.Fatalf("marshal hasil: %v", err)
		}
		if err := os.WriteFile(*outFile, data, 0o644); err != nil {
			log.Fatalf("tulis file: %v", err)
		}
		log.Printf("hasil ditulis ke %s", *outFile)
	}

	// Gate PoC: intent exact match >= 90%.
	if report.Summary.IntentExactPct < 90.0 {
		log.Fatalf("\nGATE M6 TIDAK LOLOS: intent exact match %.1f%% (target >= 90%%)",
			report.Summary.IntentExactPct)
	}
	log.Println("\n✓ GATE M6 LOLOS")
}

// ── Gold loading ───────────────────────────────────────────────────────────

func loadGold(path string) ([]GoldCase, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("baca %s: %w", path, err)
	}

	var gf GoldFile
	if err := yaml.Unmarshal(data, &gf); err != nil {
		return nil, fmt.Errorf("parse YAML: %w", err)
	}

	seen := make(map[string]struct{}, len(gf.Cases))
	for _, c := range gf.Cases {
		if c.ID == "" {
			return nil, fmt.Errorf("ada gold case tanpa id")
		}
		if _, dup := seen[c.ID]; dup {
			return nil, fmt.Errorf("gold case %q duplikat", c.ID)
		}
		seen[c.ID] = struct{}{}

		if c.Expect != nil && len(c.Expect.Dimensions) > 0 && len(c.Expect.DimensionsAnyOf) > 0 {
			return nil, fmt.Errorf("%s: pakai `dimensions` ATAU `dimensions_any_of`, jangan dua-duanya", c.ID)
		}
	}
	for _, c := range gf.Cases {
		if c.ContextOf == "" {
			continue
		}
		if _, ok := seen[c.ContextOf]; !ok {
			return nil, fmt.Errorf("%s: context_of %q tidak ada di gold file", c.ID, c.ContextOf)
		}
	}

	return gf.Cases, nil
}

func filterCases(cases []GoldCase, filter string) []GoldCase {
	want := strings.Split(filter, ",")
	var out []GoldCase
	for _, c := range cases {
		for _, w := range want {
			if strings.TrimSpace(w) == c.ID {
				out = append(out, c)
				break
			}
		}
	}
	return out
}

// ── Eval engine ────────────────────────────────────────────────────────────

// caseRun adalah hasil EKSEKUSI satu kasus (panggilan planner), terpisah dari
// SCORING. Pemisahan ini yang memungkinkan memoisasi: kasus yang jadi induk
// context_of dieksekusi sekali dan hasilnya dipakai ulang.
type caseRun struct {
	intent    *planner.QueryIntent
	err       error
	latencyMs float64
}

type runner struct {
	pl      *planner.Planner
	byID    map[string]*GoldCase
	memo    map[string]*caseRun
	running map[string]bool // deteksi siklus context_of
}

// execute menjalankan satu kasus TEPAT SEKALI dan menyimpan hasilnya.
//
// Latency yang dicatat hanya rentang panggilan p.Plan kasus ini sendiri.
// Latency induk tidak ikut — kalau ikut, p95 jadi akumulasi rantai refinement
// dan tidak bisa dibandingkan dengan gate 8 detik.
func (r *runner) execute(ctx context.Context, id string) *caseRun {
	if run, ok := r.memo[id]; ok {
		return run
	}
	c, ok := r.byID[id]
	if !ok {
		return &caseRun{err: fmt.Errorf("kasus %q tidak ada di gold file", id)}
	}
	if r.running[id] {
		return &caseRun{err: fmt.Errorf("siklus context_of terdeteksi di %q", id)}
	}
	r.running[id] = true
	defer delete(r.running, id)

	var prior *planner.QueryIntent
	if c.ContextOf != "" {
		parent := r.execute(ctx, c.ContextOf)
		if parent.err != nil {
			run := &caseRun{err: fmt.Errorf("induk %s gagal: %w", c.ContextOf, parent.err)}
			r.memo[id] = run
			return run
		}
		prior = parent.intent
	}

	// Clock diset EKSPLISIT tiap kasus. SetClock mengabaikan nil, jadi kasus
	// tanpa eval_date harus tetap diberi jam nyata — kalau tidak, ia mewarisi
	// tanggal beku dari kasus sebelumnya.
	now := time.Now().UTC()
	if c.EvalDate != "" {
		t, err := time.Parse("2006-01-02", c.EvalDate)
		if err != nil {
			run := &caseRun{err: fmt.Errorf("eval_date %q tidak valid: %w", c.EvalDate, err)}
			r.memo[id] = run
			return run
		}
		now = t
	}
	r.pl.SetClock(func() time.Time { return now })

	start := time.Now()
	intent, err := r.pl.Plan(ctx, c.Question, prior)
	lat := float64(time.Since(start).Milliseconds())

	run := &caseRun{intent: intent, err: err, latencyMs: lat}
	r.memo[id] = run
	return run
}

// effectiveExpect menggabungkan expect kasus dengan expect induknya.
//
// Sumbernya GOLD FILE, bukan intent aktual induk. Lihat catatan di header file.
func (r *runner) effectiveExpect(id string, seen map[string]bool) (*Expect, error) {
	c, ok := r.byID[id]
	if !ok {
		return nil, fmt.Errorf("kasus %q tidak ada di gold file", id)
	}
	if seen[id] {
		return nil, fmt.Errorf("siklus context_of terdeteksi di %q", id)
	}
	seen[id] = true

	var base *Expect
	if c.ContextOf != "" {
		var err error
		base, err = r.effectiveExpect(c.ContextOf, seen)
		if err != nil {
			return nil, err
		}
	}
	return mergeExpect(base, c.Expect), nil
}

// mergeExpect menimpa field base dengan field child yang terisi.
//
// Catatan: field yang sudah terisi di base TIDAK bisa dikosongkan lagi oleh
// child (mis. membuang filter warisan). Belum ada gold case yang butuh itu;
// kalau nanti perlu, tambahkan penanda eksplisit — jangan pakai nilai kosong,
// karena kosong sudah berarti "warisi".
func mergeExpect(base, child *Expect) *Expect {
	if base == nil && child == nil {
		return nil
	}
	out := Expect{}
	if base != nil {
		out = *base
	}
	if child == nil {
		return &out
	}

	if len(child.Metrics) > 0 {
		out.Metrics = child.Metrics
	}
	if len(child.Dimensions) > 0 {
		out.Dimensions = child.Dimensions
		out.DimensionsAnyOf = nil
	}
	if len(child.DimensionsAnyOf) > 0 {
		out.DimensionsAnyOf = child.DimensionsAnyOf
		out.Dimensions = nil
	}
	if child.TableVariant != "" {
		out.TableVariant = child.TableVariant
	}
	if child.TimeGrain != "" {
		out.TimeGrain = child.TimeGrain
	}
	if child.DateFrom != "" {
		out.DateFrom = child.DateFrom
	}
	if child.DateTo != "" {
		out.DateTo = child.DateTo
	}
	if len(child.Filters) > 0 {
		out.Filters = child.Filters
	}
	if len(child.OrderBy) > 0 {
		out.OrderBy = child.OrderBy
	}
	if child.Limit > 0 {
		out.Limit = child.Limit
	}
	return &out
}

func runEval(ctx context.Context, cat *catalog.Catalog, llmClient llm.Client, cachePath string,
	all, selected []GoldCase, cfg RunConfig) *EvalReport {

	report := &EvalReport{
		Timestamp: time.Now().UTC().Format(time.RFC3339),
		Config:    cfg,
		Cases:     make([]CaseResult, 0, len(selected)),
	}

	byID := make(map[string]*GoldCase, len(all))
	for i := range all {
		byID[all[i].ID] = &all[i]
	}

	// Satu planner untuk seluruh run. Sebelumnya dibuat ulang tiap kasus, yang
	// berarti retriever + embedding dibangun ulang sebanyak jumlah kasus.
	r := &runner{
		pl:      planner.NewWithCache(cat, llmClient, cachePath),
		byID:    byID,
		memo:    make(map[string]*caseRun),
		running: make(map[string]bool),
	}

	var latencies []float64

	for i := range selected {
		c := &selected[i]
		log.Printf("[%s] %s", c.ID, c.Question)

		run := r.execute(ctx, c.ID)
		result := scoreCase(r, c, run)
		result.LatencyMs = run.latencyMs
		latencies = append(latencies, run.latencyMs)
		report.Cases = append(report.Cases, result)

		statusEmoji := "✗"
		switch result.Status {
		case "pass":
			statusEmoji = "✓"
		case "error":
			statusEmoji = "!"
		}
		log.Printf("  %s %s (%.0f ms)", statusEmoji, result.Status, result.LatencyMs)
		if result.Error != "" {
			log.Printf("  %s", result.Error)
		}
	}

	report.Summary = calcSummary(report.Cases, latencies)
	return report
}

// scoreCase menilai hasil eksekusi terhadap expect efektif.
func scoreCase(r *runner, c *GoldCase, run *caseRun) CaseResult {
	result := CaseResult{
		ID:       c.ID,
		Question: c.Question,
		Status:   "fail",
	}

	if run.err != nil {
		result.Status = "error"
		result.Error = run.err.Error()
		return result
	}
	intent := run.intent
	if intent == nil {
		result.Status = "error"
		result.Error = "planner mengembalikan intent nil tanpa error"
		return result
	}

	result.ActualIntent = intent
	result.Clarification = intent.ClarificationNeeded
	result.Unmapped = intent.Unmapped
	result.Suggestions = intent.Suggestions

	// ── Kasus yang mengharapkan clarification/error ─────────────────────

	if c.ClarificationExpected {
		if intent.ClarificationNeeded == "" && len(intent.Unmapped) == 0 {
			result.Error = fmt.Sprintf(
				"diharapkan clarification_needed, tapi model mengeluarkan intent: metrics=%v dims=%v",
				intent.Metrics, intent.Dimensions)
			return result
		}
		// expect_unmapped / expect_suggestions jadi syarat tambahan, bukan
		// jalur terpisah — sebelumnya keduanya tidak pernah diperiksa untuk
		// kasus clarification.
		if len(c.UnmappedExpected) > 0 {
			if miss, ok := missingUnmapped(intent.Unmapped, c.UnmappedExpected); !ok {
				result.Error = fmt.Sprintf("unmapped %q tidak ditemukan (got %v)", miss, intent.Unmapped)
				return result
			}
		}
		if len(c.SuggestionsExpected) > 0 {
			if miss, ok := missingSuggestion(intent.Suggestions, c.SuggestionsExpected); !ok {
				result.Error = fmt.Sprintf("suggestion %q tidak ditemukan (got %v)", miss, intent.Suggestions)
				return result
			}
		}
		result.Status = "pass"
		return result
	}

	if c.ErrorExpected != "" {
		// Guard bekerja di luar planner, jadi yang bisa dinilai di sini hanya
		// apakah intent yang dihasilkan MEMANG akan memicu guard itu.
		if c.ErrorExpected == "DATE_RANGE_TOO_WIDE" {
			if intent.ClarificationNeeded != "" {
				result.Status = "pass"
				return result
			}
			from, err1 := time.Parse("2006-01-02", intent.DateFrom)
			to, err2 := time.Parse("2006-01-02", intent.DateTo)
			if err1 == nil && err2 == nil {
				days := to.Sub(from).Hours() / 24
				if days > 92 && intent.TimeGrain == "day" {
					result.Status = "pass"
					return result
				}
				result.Error = fmt.Sprintf(
					"guard DATE_RANGE_TOO_WIDE tidak akan kena: %s..%s grain=%s (%.0f hari)",
					intent.DateFrom, intent.DateTo, intent.TimeGrain, days)
				return result
			}
		}
		result.Error = fmt.Sprintf("diharapkan error %q, tapi planner mengembalikan intent valid", c.ErrorExpected)
		return result
	}

	if len(c.UnmappedExpected) > 0 {
		if miss, ok := missingUnmapped(intent.Unmapped, c.UnmappedExpected); !ok {
			result.Error = fmt.Sprintf("diharapkan unmapped %q, tidak ditemukan", miss)
			return result
		}
		result.Status = "pass"
		return result
	}

	if len(c.SuggestionsExpected) > 0 {
		if miss, ok := missingSuggestion(intent.Suggestions, c.SuggestionsExpected); !ok {
			result.Error = fmt.Sprintf("diharapkan suggestion %q, tidak ditemukan", miss)
			return result
		}
		result.Status = "pass"
		return result
	}

	// ── Kasus ber-expect ────────────────────────────────────────────────

	exp, err := r.effectiveExpect(c.ID, map[string]bool{})
	if err != nil {
		result.Status = "error"
		result.Error = err.Error()
		return result
	}
	if exp == nil {
		result.Status = "error"
		result.Error = "gold case tanpa expect (dan bukan kasus clarification/error)"
		return result
	}
	result.Scored = true
	result.ExpectedIntent = exp

	// Model minta klarifikasi padahal kasus ini punya jawaban: gagal, dan
	// alasannya harus terbaca — bukan muncul sebagai "metrics kosong".
	if intent.ClarificationNeeded != "" {
		result.Error = fmt.Sprintf("model minta klarifikasi padahal kasus ini punya jawaban: %s",
			intent.ClarificationNeeded)
		return result
	}

	// Metric — IKUT menentukan pass/fail (exact set match).
	result.MetricPrecision, result.MetricRecall = calcMetricScore(intent.Metrics, exp.Metrics)
	result.MetricF1 = f1(result.MetricPrecision, result.MetricRecall)
	result.MetricMatch = slices.Equal(sortStrings(intent.Metrics), sortStrings(exp.Metrics))

	result.DimMatch = dimsMatch(intent.Dimensions, exp)
	// Varian dinilai hanya kalau gold menyebutkannya. Intent yang tidak
	// mengisi table_variant berarti "daily", jadi keduanya dinormalkan dulu —
	// tanpa itu gold "daily" tidak akan pernah cocok dengan intent yang benar.
	result.VariantMatch = exp.TableVariant == "" ||
		normVariant(intent.TableVariant) == normVariant(exp.TableVariant)

	result.GrainMatch = exp.TimeGrain == "" || intent.TimeGrain == exp.TimeGrain

	result.DateFromMatch = exp.DateFrom == "" || intent.DateFrom == exp.DateFrom
	result.DateToMatch = exp.DateTo == "" || intent.DateTo == exp.DateTo
	result.DateMatch = result.DateFromMatch && result.DateToMatch

	// Filter dinilai dua arah: filter yang hilang MAUPUN filter yang tidak
	// diminta sama-sama mengubah angka hasil query.
	result.FilterMatch = filtersEqual(intent.Filters, exp.Filters)

	// order_by dan limit hanya dinilai kalau gold menyebutkannya. Keduanya
	// tidak mengubah nilai angka, cuma penyajian — jadi tidak ada penalti
	// untuk yang berlebih.
	result.OrderMatch = len(exp.OrderBy) == 0 || orderEqual(intent.OrderBy, exp.OrderBy)
	result.LimitMatch = exp.Limit == 0 || intent.Limit == exp.Limit

	var reasons []string
	if !result.MetricMatch {
		reasons = append(reasons, fmt.Sprintf("metrics: want %v got %v", exp.Metrics, intent.Metrics))
	}
	if !result.DimMatch {
		want := fmt.Sprintf("%v", exp.Dimensions)
		if len(exp.DimensionsAnyOf) > 0 {
			want = fmt.Sprintf("salah satu dari %v", exp.DimensionsAnyOf)
		}
		reasons = append(reasons, fmt.Sprintf("dimensi: want %s got %v", want, intent.Dimensions))
	}
	if !result.VariantMatch {
		reasons = append(reasons, fmt.Sprintf("table_variant: want %q got %q",
			normVariant(exp.TableVariant), normVariant(intent.TableVariant)))
	}
	if !result.GrainMatch {
		reasons = append(reasons, fmt.Sprintf("grain: want %q got %q", exp.TimeGrain, intent.TimeGrain))
	}
	if !result.DateFromMatch {
		reasons = append(reasons, fmt.Sprintf("date_from: want %q got %q", exp.DateFrom, intent.DateFrom))
	}
	if !result.DateToMatch {
		reasons = append(reasons, fmt.Sprintf("date_to: want %q got %q", exp.DateTo, intent.DateTo))
	}
	if !result.FilterMatch {
		reasons = append(reasons, fmt.Sprintf("filter: want %s got %s",
			fmtFilters(exp.Filters), fmtActualFilters(intent.Filters)))
	}
	if !result.OrderMatch {
		reasons = append(reasons, fmt.Sprintf("order_by: want %v got %v", exp.OrderBy, intent.OrderBy))
	}
	if !result.LimitMatch {
		reasons = append(reasons, fmt.Sprintf("limit: want %d got %d", exp.Limit, intent.Limit))
	}

	if len(reasons) == 0 {
		result.Status = "pass"
		return result
	}
	result.Error = strings.Join(reasons, "; ")
	return result
}

// ── Scoring helpers ────────────────────────────────────────────────────────

// normVariant menyamakan "" dengan "daily" — intent yang tidak menyebut varian
// memang dirender sebagai daily.
func normVariant(v string) string {
	if v == "" {
		return "daily"
	}
	return v
}

func calcMetricScore(actual, expected []string) (precision, recall float64) {
	if len(expected) == 0 && len(actual) == 0 {
		return 1.0, 1.0
	}

	actualSet := make(map[string]struct{}, len(actual))
	for _, a := range actual {
		actualSet[a] = struct{}{}
	}

	truePositives := 0
	for _, e := range expected {
		if _, ok := actualSet[e]; ok {
			truePositives++
		}
	}

	// Penyebut precision memakai jumlah metric UNIK — kalau memakai len(actual)
	// mentah, metric duplikat menurunkan precision dua kali untuk satu kesalahan.
	if len(actualSet) > 0 {
		precision = float64(truePositives) / float64(len(actualSet))
	}
	if len(expected) > 0 {
		recall = float64(truePositives) / float64(len(expected))
	}
	return precision, recall
}

func f1(precision, recall float64) float64 {
	if precision+recall == 0 {
		return 0
	}
	return 2 * precision * recall / (precision + recall)
}

func dimsMatch(actual []string, exp *Expect) bool {
	if len(exp.DimensionsAnyOf) > 0 {
		got := sortStrings(actual)
		for _, alt := range exp.DimensionsAnyOf {
			if slices.Equal(got, sortStrings(alt)) {
				return true
			}
		}
		return false
	}
	return slices.Equal(sortStrings(actual), sortStrings(exp.Dimensions))
}

func filtersEqual(actual []planner.Filter, expected []FilterExpect) bool {
	if len(actual) != len(expected) {
		return false
	}
	for _, exp := range expected {
		found := false
		for _, act := range actual {
			if act.Field == exp.Field && act.Operator == exp.Operator && slices.Equal(act.Values, exp.Values) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func orderEqual(actual []planner.OrderSpec, expected []OrderByExpect) bool {
	if len(actual) != len(expected) {
		return false
	}
	for i := range expected {
		if actual[i].Field != expected[i].Field || actual[i].Dir != expected[i].Dir {
			return false
		}
	}
	return true
}

func missingUnmapped(actual, expected []string) (string, bool) {
	for _, want := range expected {
		found := false
		for _, got := range actual {
			if strings.Contains(strings.ToLower(got), strings.ToLower(want)) {
				found = true
				break
			}
		}
		if !found {
			return want, false
		}
	}
	return "", true
}

func missingSuggestion(actual, expected []string) (string, bool) {
	for _, want := range expected {
		found := false
		for _, got := range actual {
			if strings.EqualFold(got, want) {
				found = true
				break
			}
		}
		if !found {
			return want, false
		}
	}
	return "", true
}

func sortStrings(s []string) []string {
	out := make([]string, len(s))
	copy(out, s)
	sort.Strings(out)
	return out
}

func fmtFilters(fs []FilterExpect) string {
	if len(fs) == 0 {
		return "[]"
	}
	parts := make([]string, 0, len(fs))
	for _, f := range fs {
		parts = append(parts, fmt.Sprintf("%s %s %v", f.Field, f.Operator, f.Values))
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func fmtActualFilters(fs []planner.Filter) string {
	if len(fs) == 0 {
		return "[]"
	}
	parts := make([]string, 0, len(fs))
	for _, f := range fs {
		parts = append(parts, fmt.Sprintf("%s %s %v", f.Field, f.Operator, f.Values))
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// ── Summary calculation ────────────────────────────────────────────────────

func calcSummary(cases []CaseResult, latencies []float64) Summary {
	s := Summary{Total: len(cases)}

	var scored float64
	for _, c := range cases {
		if c.Status == "pass" {
			s.Passed++
		} else {
			s.Failed++
		}
		if !c.Scored {
			continue
		}
		scored++
		s.MetricPrecAvg += c.MetricPrecision
		s.MetricRecallAvg += c.MetricRecall
		s.MetricF1Avg += c.MetricF1
		if c.MetricMatch {
			s.MetricExactPct++
		}
		if c.DimMatch {
			s.DimMatchPct++
		}
		if c.GrainMatch {
			s.GrainAccPct++
		}
		if c.DateMatch {
			s.DateMatchPct++
		}
		if c.FilterMatch {
			s.FilterMatchPct++
		}
	}

	s.Scored = int(scored)

	if n := float64(len(cases)); n > 0 {
		s.IntentExactPct = float64(s.Passed) / n * 100.0
	}
	if scored > 0 {
		s.MetricPrecAvg = s.MetricPrecAvg / scored * 100.0
		s.MetricRecallAvg = s.MetricRecallAvg / scored * 100.0
		s.MetricF1Avg = s.MetricF1Avg / scored * 100.0
		s.MetricExactPct = s.MetricExactPct / scored * 100.0
		s.DimMatchPct = s.DimMatchPct / scored * 100.0
		s.GrainAccPct = s.GrainAccPct / scored * 100.0
		s.DateMatchPct = s.DateMatchPct / scored * 100.0
		s.FilterMatchPct = s.FilterMatchPct / scored * 100.0
	}

	if len(latencies) > 0 {
		s.P50Ms = percentile(latencies, 50)
		s.P95Ms = percentile(latencies, 95)
	}

	return s
}

func percentile(data []float64, p float64) float64 {
	if len(data) == 0 {
		return 0
	}
	sorted := make([]float64, len(data))
	copy(sorted, data)
	sort.Float64s(sorted)

	k := (p / 100.0) * float64(len(sorted)-1)
	f := math.Floor(k)
	c := math.Ceil(k)
	if f == c {
		return sorted[int(k)]
	}
	return sorted[int(f)]*(c-k) + sorted[int(c)]*(k-f)
}

// ── Output ─────────────────────────────────────────────────────────────────

func printSummary(report *EvalReport) {
	s := report.Summary
	fmt.Println("\n" + strings.Repeat("─", 78))
	fmt.Println("M6 EVAL REPORT")
	fmt.Printf("Timestamp: %s\n", report.Timestamp)
	fmt.Printf("Model:     %s @ %s\n", report.Config.Model, report.Config.BaseURL)
	fmt.Printf("Embedding: %s (cache ada: %v)\n", report.Config.EmbedModel, report.Config.EmbedCacheHit)
	fmt.Println(strings.Repeat("─", 78))

	fmt.Printf("\n%-6s  %-6s  %-6s  %-6s  %-5s  %-5s  %-5s  %-5s  %10s\n",
		"ID", "Status", "Metric", "F1", "Dim", "Grain", "Date", "Filt", "Latency")
	fmt.Println(strings.Repeat("-", 78))

	for _, c := range report.Cases {
		if c.Scored {
			fmt.Printf("%-6s  %-6s  %-6s  %-6.0f  %-5s  %-5s  %-5s  %-5s  %8.0f ms\n",
				c.ID, c.Status, tick(c.MetricMatch), c.MetricF1*100,
				tick(c.DimMatch), tick(c.GrainMatch), tick(c.DateMatch), tick(c.FilterMatch),
				c.LatencyMs)
		} else {
			fmt.Printf("%-6s  %-6s  %-6s  %-6s  %-5s  %-5s  %-5s  %-5s  %8.0f ms\n",
				c.ID, c.Status, "-", "-", "-", "-", "-", "-", c.LatencyMs)
		}
		if c.Error != "" {
			fmt.Printf("        %s\n", c.Error)
		}
		if c.Clarification != "" {
			fmt.Printf("        clarification: %s\n", c.Clarification)
		}
	}

	fmt.Println(strings.Repeat("─", 78))
	fmt.Printf("\nSUMMARY (%d kasus dijalankan, %d di antaranya punya expect):\n", s.Total, s.Scored)
	fmt.Printf("  ✓ Passed:            %d (%.1f%%)   <- gate M6: >= 90%%\n", s.Passed, s.IntentExactPct)
	fmt.Printf("  ✗ Failed:            %d\n", s.Failed)
	fmt.Println("  ── penyebut di bawah ini: kasus ber-expect saja ──")
	fmt.Printf("  Metric exact match:  %.1f%%\n", s.MetricExactPct)
	fmt.Printf("  Metric F1:           %.1f%%   <- CONTRACTS §6: >= 95%%\n", s.MetricF1Avg)
	fmt.Printf("  Metric precision:    %.1f%%\n", s.MetricPrecAvg)
	fmt.Printf("  Metric recall:       %.1f%%\n", s.MetricRecallAvg)
	fmt.Printf("  Dim match:           %.1f%%\n", s.DimMatchPct)
	fmt.Printf("  Grain accuracy:      %.1f%%\n", s.GrainAccPct)
	fmt.Printf("  Date match:          %.1f%%\n", s.DateMatchPct)
	fmt.Printf("  Filter match:        %.1f%%\n", s.FilterMatchPct)
	fmt.Printf("  Latency p50:         %.0f ms\n", s.P50Ms)
	fmt.Printf("  Latency p95:         %.0f ms   <- gate PoC: < 8000 ms\n", s.P95Ms)
	fmt.Println(strings.Repeat("─", 78))

	if s.Failed == 0 {
		return
	}
	fmt.Println("\nKEGAGALAN:")
	for _, c := range report.Cases {
		if c.Status == "pass" {
			continue
		}
		fmt.Printf("  [%s] %s\n", c.ID, c.Question)
		if c.Error != "" {
			fmt.Printf("    → %s\n", c.Error)
		}
		if c.ActualIntent != nil {
			fmt.Printf("    → got: metrics=%v dims=%v grain=%s %s..%s filters=%s\n",
				c.ActualIntent.Metrics, c.ActualIntent.Dimensions, c.ActualIntent.TimeGrain,
				c.ActualIntent.DateFrom, c.ActualIntent.DateTo, fmtActualFilters(c.ActualIntent.Filters))
		}
	}
}

func tick(ok bool) string {
	if ok {
		return "✓"
	}
	return "✗"
}

func getEnvDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func parseInt(s string) (int, error) {
	var n int
	if _, err := fmt.Sscanf(s, "%d", &n); err != nil {
		return 0, err
	}
	return n, nil
}
