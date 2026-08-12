// Test untuk logika scoring evalrun. TIDAK butuh LM Studio.
//
// Harness eval yang salah menghasilkan angka yang salah, dan angka yang salah
// dipakai buat keputusan produk. Bagian yang murni logika — warisan expect,
// gate metric, memoisasi context_of — karena itu diuji sendiri, tidak cuma
// "kelihatan jalan waktu dipakai".
package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"kpi-sql-ai/backend/internal/catalog"
	"kpi-sql-ai/backend/internal/llm"
	"kpi-sql-ai/backend/internal/planner"
)

// ── Fixture: rantai refinement g001 -> g002 -> g003 -> g004 ────────────────

func chainCases() []GoldCase {
	return []GoldCase{
		{
			ID:       "g001",
			Question: "CSSR sama payload per site di region PUMA, Desember 2023",
			Expect: &Expect{
				Metrics:    []string{"cssr", "payload_mbyte"},
				Dimensions: []string{"site"},
				TimeGrain:  "day",
				DateFrom:   "2023-12-01",
				DateTo:     "2023-12-31",
				Filters:    []FilterExpect{{Field: "region", Operator: "in", Values: []string{"PUMA"}}},
			},
		},
		{
			ID:        "g002",
			Question:  "sama tapi weekly",
			ContextOf: "g001",
			Expect: &Expect{
				Metrics:    []string{"cssr", "payload_mbyte"},
				Dimensions: []string{"site"},
				TimeGrain:  "week",
			},
		},
		{
			ID:        "g003",
			Question:  "naikin ke level region",
			ContextOf: "g002",
			Expect: &Expect{
				Dimensions: []string{"region"},
				TimeGrain:  "week",
			},
		},
		{
			ID:        "g004",
			Question:  "tambahin drop rate, urutin dari CSSR paling jelek, top 20",
			ContextOf: "g003",
			Expect: &Expect{
				Metrics: []string{"cssr", "payload_mbyte", "e_rab_drop_rate"},
				OrderBy: []OrderByExpect{{Field: "cssr", Dir: "asc"}},
				Limit:   20,
			},
		},
	}
}

func newRunner(cases []GoldCase) *runner {
	byID := make(map[string]*GoldCase, len(cases))
	for i := range cases {
		byID[cases[i].ID] = &cases[i]
	}
	return &runner{byID: byID, memo: map[string]*caseRun{}, running: map[string]bool{}}
}

// TestEffectiveExpectInheritance mengunci aturan warisan `context_of`.
//
// Tanpa ini g003 dinilai terhadap `metrics: []` dan g004 terhadap
// `dimensions: []` — dua kasus paling penting di skrip demo otomatis gagal
// karena harness-nya, bukan karena modelnya.
func TestEffectiveExpectInheritance(t *testing.T) {
	r := newRunner(chainCases())

	exp3, err := r.effectiveExpect("g003", map[string]bool{})
	if err != nil {
		t.Fatalf("g003: %v", err)
	}
	// Metric diwarisi dari g001 lewat g002.
	if got, want := exp3.Metrics, []string{"cssr", "payload_mbyte"}; !equalStrings(got, want) {
		t.Errorf("g003 metrics = %v, mau %v", got, want)
	}
	// Dimensi ditimpa oleh g003 sendiri.
	if got, want := exp3.Dimensions, []string{"region"}; !equalStrings(got, want) {
		t.Errorf("g003 dimensions = %v, mau %v", got, want)
	}
	// Tanggal & filter diwarisi dari g001.
	if exp3.DateFrom != "2023-12-01" || exp3.DateTo != "2023-12-31" {
		t.Errorf("g003 tanggal = %s..%s, mau 2023-12-01..2023-12-31", exp3.DateFrom, exp3.DateTo)
	}
	if len(exp3.Filters) != 1 || exp3.Filters[0].Field != "region" {
		t.Errorf("g003 filters = %v, mau region PUMA diwarisi dari g001", exp3.Filters)
	}
	if exp3.TimeGrain != "week" {
		t.Errorf("g003 grain = %q, mau week", exp3.TimeGrain)
	}

	exp4, err := r.effectiveExpect("g004", map[string]bool{})
	if err != nil {
		t.Fatalf("g004: %v", err)
	}
	if got, want := exp4.Dimensions, []string{"region"}; !equalStrings(got, want) {
		t.Errorf("g004 dimensions = %v, mau %v (warisan g003)", got, want)
	}
	if got, want := exp4.Metrics, []string{"cssr", "payload_mbyte", "e_rab_drop_rate"}; !equalStrings(got, want) {
		t.Errorf("g004 metrics = %v, mau %v", got, want)
	}
	if exp4.Limit != 20 || len(exp4.OrderBy) != 1 {
		t.Errorf("g004 order/limit = %v / %d, mau [{cssr asc}] / 20", exp4.OrderBy, exp4.Limit)
	}
}

// TestEffectiveExpectCycle memastikan context_of melingkar tidak bikin harness
// rekursi tanpa henti.
func TestEffectiveExpectCycle(t *testing.T) {
	r := newRunner([]GoldCase{
		{ID: "a", ContextOf: "b", Expect: &Expect{TimeGrain: "day"}},
		{ID: "b", ContextOf: "a", Expect: &Expect{TimeGrain: "week"}},
	})
	if _, err := r.effectiveExpect("a", map[string]bool{}); err == nil {
		t.Fatal("siklus context_of harusnya error, tapi lolos")
	}
}

// TestMetricGate: metric HARUS menentukan pass/fail. Ini cacat terpenting di
// harness lama — semua field lain benar, metric salah total, tetap "pass".
func TestMetricGate(t *testing.T) {
	cases := chainCases()
	r := newRunner(cases)

	base := planner.QueryIntent{
		Metrics:    []string{"cssr", "payload_mbyte"},
		Dimensions: []string{"site"},
		TimeGrain:  "day",
		DateFrom:   "2023-12-01",
		DateTo:     "2023-12-31",
		Filters:    []planner.Filter{{Field: "region", Operator: "in", Values: []string{"PUMA"}}},
	}

	tests := []struct {
		name    string
		mutate  func(*planner.QueryIntent)
		want    string
		wantMet bool
	}{
		{"semua benar", func(*planner.QueryIntent) {}, "pass", true},
		{"metric salah total", func(i *planner.QueryIntent) {
			i.Metrics = []string{"traffic_erl"}
		}, "fail", false},
		{"metric kurang satu", func(i *planner.QueryIntent) {
			i.Metrics = []string{"cssr"}
		}, "fail", false},
		{"metric kelebihan satu", func(i *planner.QueryIntent) {
			i.Metrics = []string{"cssr", "payload_mbyte", "traffic_erl"}
		}, "fail", false},
		{"metric urutan beda", func(i *planner.QueryIntent) {
			i.Metrics = []string{"payload_mbyte", "cssr"}
		}, "pass", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			intent := base
			intent.Metrics = append([]string{}, base.Metrics...)
			tt.mutate(&intent)

			got := scoreCase(r, r.byID["g001"], &caseRun{intent: &intent})
			if got.Status != tt.want {
				t.Errorf("status = %q, mau %q (error: %s)", got.Status, tt.want, got.Error)
			}
			if got.MetricMatch != tt.wantMet {
				t.Errorf("MetricMatch = %v, mau %v", got.MetricMatch, tt.wantMet)
			}
			if !got.Scored {
				t.Error("kasus ber-expect harus Scored=true")
			}
		})
	}
}

// TestFilterGateBothDirections: filter yang HILANG dan filter yang tidak
// diminta sama-sama mengubah angka hasil query, jadi dua-duanya harus gagal.
func TestFilterGateBothDirections(t *testing.T) {
	r := newRunner(chainCases())

	// Filter hilang padahal diminta.
	intent := planner.QueryIntent{
		Metrics: []string{"cssr", "payload_mbyte"}, Dimensions: []string{"site"},
		TimeGrain: "day", DateFrom: "2023-12-01", DateTo: "2023-12-31",
	}
	if got := scoreCase(r, r.byID["g001"], &caseRun{intent: &intent}); got.FilterMatch {
		t.Error("filter hilang harusnya FilterMatch=false")
	}

	// Filter berlebih padahal tidak diminta.
	noFilter := GoldCase{ID: "x", Expect: &Expect{
		Metrics: []string{"cssr"}, Dimensions: []string{"site"}, TimeGrain: "day",
	}}
	r2 := newRunner([]GoldCase{noFilter})
	extra := planner.QueryIntent{
		Metrics: []string{"cssr"}, Dimensions: []string{"site"}, TimeGrain: "day",
		Filters: []planner.Filter{{Field: "region", Operator: "in", Values: []string{"PUMA"}}},
	}
	if got := scoreCase(r2, r2.byID["x"], &caseRun{intent: &extra}); got.FilterMatch {
		t.Error("filter tak diminta harusnya FilterMatch=false")
	}
}

// TestClarificationOnScoredCaseFails mengunci P5 dari arah sebaliknya: minta
// klarifikasi untuk pertanyaan yang jelas juga salah.
func TestClarificationOnScoredCaseFails(t *testing.T) {
	r := newRunner(chainCases())
	intent := planner.QueryIntent{ClarificationNeeded: "metric mana?"}
	got := scoreCase(r, r.byID["g001"], &caseRun{intent: &intent})
	if got.Status != "fail" {
		t.Errorf("status = %q, mau fail", got.Status)
	}
}

// TestDimsAnyOf — g020 punya dua jawaban yang sama-sama benar.
func TestDimsAnyOf(t *testing.T) {
	exp := &Expect{DimensionsAnyOf: [][]string{{"cell"}, {"cell", "region"}}}

	for _, tc := range []struct {
		got  []string
		want bool
	}{
		{[]string{"cell"}, true},
		{[]string{"cell", "region"}, true},
		{[]string{"region", "cell"}, true}, // urutan tidak penting
		{[]string{"region"}, false},
		{[]string{"site"}, false},
	} {
		if got := dimsMatch(tc.got, exp); got != tc.want {
			t.Errorf("dimsMatch(%v) = %v, mau %v", tc.got, got, tc.want)
		}
	}
}

// TestLoadGoldValidation — gold file yang ambigu harus ditolak saat load,
// bukan diam-diam menghasilkan angka yang salah.
func TestLoadGoldValidation(t *testing.T) {
	for _, tc := range []struct {
		name string
		yaml string
	}{
		{"dimensions + dimensions_any_of", `
cases:
  - id: g001
    question: "x"
    expect:
      metrics: [cssr]
      dimensions: [cell]
      dimensions_any_of: [[cell], [cell, region]]
`},
		{"context_of menunjuk kasus yang tidak ada", `
cases:
  - id: g002
    question: "x"
    context_of: g999
    expect:
      metrics: [cssr]
`},
		{"id duplikat", `
cases:
  - id: g001
    question: "x"
    expect: { metrics: [cssr] }
  - id: g001
    question: "y"
    expect: { metrics: [cssr] }
`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "gold.yaml")
			if err := os.WriteFile(path, []byte(tc.yaml), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := loadGold(path); err == nil {
				t.Fatal("harusnya ditolak, tapi lolos")
			}
		})
	}
}

// TestGoldFileParses memastikan eval/gold.yaml yang asli tetap valid.
func TestGoldFileParses(t *testing.T) {
	cases, err := loadGold("../../eval/gold.yaml")
	if err != nil {
		t.Fatalf("gold.yaml tidak valid: %v", err)
	}
	// Batas BAWAH, bukan angka pasti. Gold set memang bertambah — 20 kasus 4G
	// (2026-07-29) lalu +6 kasus 2G/5G (2026-07-30) — dan assert angka pasti
	// membuat setiap penambahan yang sah bikin test ini merah, yang melatih
	// orang menaikkan angkanya tanpa membaca. Yang benar-benar perlu dijaga —
	// ID kosong, ID duplikat, `context_of` menunjuk kasus yang tidak ada,
	// `dimensions` bentrok dengan `dimensions_any_of` — sudah ditegakkan
	// loadGold dan diperiksa di bawah.
	const minKasus = 26
	if len(cases) < minKasus {
		t.Errorf("jumlah kasus = %d, minimal %d — ada gold case yang hilang?", len(cases), minKasus)
	}

	// Tiap kasus harus bisa diselesaikan expect efektifnya (atau memang kasus
	// clarification/error).
	r := newRunner(cases)
	for i := range cases {
		c := &cases[i]
		if c.Expect == nil {
			continue
		}
		exp, err := r.effectiveExpect(c.ID, map[string]bool{})
		if err != nil {
			t.Errorf("%s: %v", c.ID, err)
			continue
		}
		if len(exp.Metrics) == 0 {
			t.Errorf("%s: expect efektif tanpa metric — gold case ini tidak akan pernah bisa lulus", c.ID)
		}
		if len(exp.Dimensions) == 0 && len(exp.DimensionsAnyOf) == 0 {
			t.Errorf("%s: expect efektif tanpa dimensi", c.ID)
		}
	}
}

// ── Memoisasi context_of ──────────────────────────────────────────────────

// stubClient menghitung berapa kali LLM dipanggil.
type stubClient struct {
	mu    sync.Mutex
	calls int
	reply string
}

func (s *stubClient) Complete(ctx context.Context, req llm.Request) (llm.Response, error) {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	return llm.Response{Content: s.reply}, nil
}

// CompleteStream ikut menaikkan `calls` supaya hitungan panggilan LLM tetap
// benar apa pun jalur yang dipakai pemanggil.
func (s *stubClient) CompleteStream(ctx context.Context, req llm.Request, onDelta func(llm.Delta)) (llm.Response, error) {
	resp, err := s.Complete(ctx, req)
	if err == nil && onDelta != nil {
		onDelta(llm.Delta{Content: resp.Content})
	}
	return resp, err
}

// Embed sengaja gagal: retriever jatuh ke keyword-only, yang cukup untuk test
// ini dan tidak butuh model embedding jalan.
func (s *stubClient) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	return nil, os.ErrNotExist
}
func (s *stubClient) Probe(ctx context.Context) error { return nil }

// TestExecuteMemoizesParents mengunci perbaikan cacat (d): rantai g001..g004
// harus 4 panggilan LLM, bukan 10.
func TestExecuteMemoizesParents(t *testing.T) {
	cat, err := catalog.Load("../../catalog")
	if err != nil {
		t.Skipf("catalog tidak bisa dimuat: %v", err)
	}

	reply, _ := json.Marshal(planner.QueryIntent{
		Metrics:    []string{"cssr", "payload_mbyte"},
		Dimensions: []string{"site"},
		TimeGrain:  "day",
		DateFrom:   "2023-12-01",
		DateTo:     "2023-12-31",
	})
	stub := &stubClient{reply: string(reply)}

	cases := chainCases()
	byID := make(map[string]*GoldCase, len(cases))
	for i := range cases {
		byID[cases[i].ID] = &cases[i]
	}
	r := &runner{
		pl:      planner.NewWithCache(cat, stub, filepath.Join(t.TempDir(), "embeddings.json")),
		byID:    byID,
		memo:    map[string]*caseRun{},
		running: map[string]bool{},
	}

	ctx := context.Background()
	for i := range cases {
		if run := r.execute(ctx, cases[i].ID); run.err != nil {
			t.Fatalf("%s: %v", cases[i].ID, run.err)
		}
	}

	if stub.calls != 4 {
		t.Errorf("panggilan LLM = %d, mau 4 (harness lama: 10)", stub.calls)
	}

	// Panggil ulang: memo harus dipakai, tidak ada panggilan LLM tambahan.
	r.execute(ctx, "g004")
	if stub.calls != 4 {
		t.Errorf("setelah execute ulang, panggilan LLM = %d, mau tetap 4", stub.calls)
	}
}

// TestExecuteClockPerCase: kasus tanpa eval_date tidak boleh mewarisi tanggal
// beku dari kasus sebelumnya.
func TestExecuteClockPerCase(t *testing.T) {
	cat, err := catalog.Load("../../catalog")
	if err != nil {
		t.Skipf("catalog tidak bisa dimuat: %v", err)
	}

	// Model menjawab dengan token relatif, jadi tanggal hasil = jam planner.
	reply, _ := json.Marshal(map[string]any{
		"metrics": []string{"payload_mbyte"}, "dimensions": []string{"site"},
		"time_grain": "day", "date_from": "@today", "date_to": "@today",
	})
	stub := &stubClient{reply: string(reply)}

	cases := []GoldCase{
		{ID: "beku", Question: "payload per site hari ini", EvalDate: "2026-07-27",
			Expect: &Expect{Metrics: []string{"payload_mbyte"}}},
		{ID: "sekarang", Question: "payload per site hari ini",
			Expect: &Expect{Metrics: []string{"payload_mbyte"}}},
	}
	byID := map[string]*GoldCase{"beku": &cases[0], "sekarang": &cases[1]}
	r := &runner{
		pl:      planner.NewWithCache(cat, stub, filepath.Join(t.TempDir(), "embeddings.json")),
		byID:    byID,
		memo:    map[string]*caseRun{},
		running: map[string]bool{},
	}

	ctx := context.Background()
	beku := r.execute(ctx, "beku")
	if beku.err != nil {
		t.Fatalf("beku: %v", beku.err)
	}
	if beku.intent.DateFrom != "2026-07-27" {
		t.Errorf("kasus ber-eval_date: date_from = %q, mau 2026-07-27", beku.intent.DateFrom)
	}

	now := r.execute(ctx, "sekarang")
	if now.err != nil {
		t.Fatalf("sekarang: %v", now.err)
	}
	today := time.Now().UTC().Format("2006-01-02")
	if now.intent.DateFrom != today {
		t.Errorf("kasus tanpa eval_date: date_from = %q, mau %q (bukan tanggal beku kasus sebelumnya)",
			now.intent.DateFrom, today)
	}
}

// ── Summary ───────────────────────────────────────────────────────────────

// TestSummaryDenominator: kasus clarification/error tidak punya metric untuk
// dinilai, jadi tidak boleh ikut jadi penyebut rata-rata.
func TestSummaryDenominator(t *testing.T) {
	cases := []CaseResult{
		{Status: "pass", Scored: true, MetricMatch: true, MetricF1: 1, DimMatch: true, GrainMatch: true, DateMatch: true, FilterMatch: true},
		{Status: "pass", Scored: true, MetricMatch: true, MetricF1: 1, DimMatch: true, GrainMatch: true, DateMatch: true, FilterMatch: true},
		{Status: "pass", Scored: false}, // kasus clarification
	}
	s := calcSummary(cases, []float64{100, 200, 300})

	if s.Scored != 2 {
		t.Errorf("Scored = %d, mau 2", s.Scored)
	}
	if s.MetricExactPct != 100 {
		t.Errorf("MetricExactPct = %.1f, mau 100 (kasus clarification tidak boleh mengencerkan)", s.MetricExactPct)
	}
	if s.MetricF1Avg != 100 {
		t.Errorf("MetricF1Avg = %.1f, mau 100", s.MetricF1Avg)
	}
	if s.IntentExactPct != 100 {
		t.Errorf("IntentExactPct = %.1f, mau 100 (penyebutnya SEMUA kasus)", s.IntentExactPct)
	}
}

// TestCalcMetricScore mengunci penyebut precision memakai metric unik.
func TestCalcMetricScore(t *testing.T) {
	p, r := calcMetricScore([]string{"cssr", "cssr"}, []string{"cssr"})
	if p != 1.0 || r != 1.0 {
		t.Errorf("duplikat: precision=%.2f recall=%.2f, mau 1.00/1.00", p, r)
	}

	p, r = calcMetricScore([]string{"cssr", "traffic_erl"}, []string{"cssr", "payload_mbyte"})
	if p != 0.5 || r != 0.5 {
		t.Errorf("separuh benar: precision=%.2f recall=%.2f, mau 0.50/0.50", p, r)
	}
	if got := f1(p, r); got != 0.5 {
		t.Errorf("F1 = %.2f, mau 0.50", got)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
