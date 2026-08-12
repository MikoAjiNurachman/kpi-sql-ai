package planner

import (
	"testing"
	"time"

	"kpi-sql-ai/backend/internal/catalog"
)

func loadCatalog(t *testing.T) *catalog.Catalog {
	t.Helper()
	cat, err := catalog.Load("../../catalog")
	if err != nil {
		t.Fatalf("load catalog: %v", err)
	}
	return cat
}

// ---------------------------------------------------------------------------
// Resolusi tanggal
// ---------------------------------------------------------------------------

// TestResolveToken_WeekStartsMonday menjaga agar minggu dihitung mulai SENIN,
// sama seperti date_trunc('week', ...) di Postgres.
//
// Versi sebelumnya memakai `today.Weekday()` langsung (minggu mulai Minggu),
// sehingga rentang "minggu lalu" bergeser satu hari dari periode yang
// dihasilkan SQL-nya sendiri.
func TestResolveToken_WeekStartsMonday(t *testing.T) {
	// 2026-07-27 adalah hari Senin.
	monday := time.Date(2026, 7, 27, 0, 0, 0, 0, time.UTC)

	cases := []struct {
		today time.Time
		token string
		want  string
	}{
		{monday, "@week_start", "2026-07-27"},
		{monday, "@last_week_start", "2026-07-20"},
		{monday, "@last_week_end", "2026-07-26"},

		// Minggu 2026-08-02 masih masuk minggu yang dimulai Senin 2026-07-27.
		{time.Date(2026, 8, 2, 0, 0, 0, 0, time.UTC), "@week_start", "2026-07-27"},
		{time.Date(2026, 8, 2, 0, 0, 0, 0, time.UTC), "@last_week_start", "2026-07-20"},

		{monday, "@today", "2026-07-27"},
		{monday, "@today-90d", "2026-04-28"},
		{monday, "@month_start", "2026-07-01"},
		{monday, "@last_month_start", "2026-06-01"},
		{monday, "@last_month_end", "2026-06-30"},
		{monday, "2023-12-01", "2023-12-01"},
	}

	for _, tc := range cases {
		t.Run(tc.token+"@"+tc.today.Format("2006-01-02"), func(t *testing.T) {
			got, err := resolveToken(tc.token, tc.today)
			if err != nil {
				t.Fatalf("resolveToken(%q): %v", tc.token, err)
			}
			if got != tc.want {
				t.Errorf("resolveToken(%q) = %q, mau %q", tc.token, got, tc.want)
			}
		})
	}
}

// TestResolveToken_RejectsGarbage: token yang tidak dikenal harus jadi error,
// bukan diteruskan apa adanya ke parameter SQL.
func TestResolveToken_RejectsGarbage(t *testing.T) {
	today := time.Date(2026, 7, 27, 0, 0, 0, 0, time.UTC)

	for _, bad := range []string{"desember", "@besok", "01/12/2023", "2023-13-45", "@today-abc"} {
		if got, err := resolveToken(bad, today); err == nil {
			t.Errorf("resolveToken(%q) seharusnya error, dapat %q", bad, got)
		}
	}
}

// TestResolveDates_SwapsReversedRange: kalau model membalik urutan tanggal,
// perbaiki daripada mengirim rentang kosong ke Postgres.
func TestResolveDates_SwapsReversedRange(t *testing.T) {
	intent := &QueryIntent{DateFrom: "2023-12-31", DateTo: "2023-12-01"}
	if err := resolveDates(intent, time.Date(2026, 7, 27, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("resolveDates: %v", err)
	}
	if intent.DateFrom != "2023-12-01" || intent.DateTo != "2023-12-31" {
		t.Errorf("rentang terbalik tidak diperbaiki: %s..%s", intent.DateFrom, intent.DateTo)
	}
}

// ---------------------------------------------------------------------------
// Refinement
// ---------------------------------------------------------------------------

// TestMergeWithPrior menutup skenario demo #2/#3/#4: pertanyaan lanjutan hanya
// menyebut yang berubah, sisanya diwarisi.
func TestMergeWithPrior(t *testing.T) {
	prior := &QueryIntent{
		Metrics:    []string{"cssr", "payload_mbyte"},
		Dimensions: []string{"site"},
		TimeGrain:  "day",
		DateFrom:   "2023-12-01",
		DateTo:     "2023-12-31",
		Filters:    []Filter{{Field: "region", Operator: "in", Values: []string{"PUMA"}}},
		Limit:      5000,
	}

	t.Run("sama tapi weekly", func(t *testing.T) {
		got := &QueryIntent{TimeGrain: "week"}
		mergeWithPrior(got, prior)

		if got.TimeGrain != "week" {
			t.Errorf("time_grain = %q, mau week", got.TimeGrain)
		}
		if len(got.Metrics) != 2 {
			t.Errorf("metrics harus diwarisi, dapat %v", got.Metrics)
		}
		if got.DateFrom != "2023-12-01" || got.DateTo != "2023-12-31" {
			t.Errorf("tanggal harus diwarisi, dapat %s..%s", got.DateFrom, got.DateTo)
		}
		if len(got.Filters) != 1 {
			t.Errorf("filter harus diwarisi, dapat %v", got.Filters)
		}
	})

	t.Run("naikin ke level region", func(t *testing.T) {
		got := &QueryIntent{Dimensions: []string{"region"}}
		mergeWithPrior(got, prior)

		if len(got.Dimensions) != 1 || got.Dimensions[0] != "region" {
			t.Errorf("dimensions = %v, mau [region]", got.Dimensions)
		}
		if len(got.Metrics) != 2 {
			t.Errorf("metrics harus diwarisi, dapat %v", got.Metrics)
		}
	})
}

func TestUnionPreserveOrder(t *testing.T) {
	got := unionPreserveOrder([]string{"cssr", "payload_mbyte"}, []string{"payload_mbyte", "e_rab_drop_rate", ""})
	want := []string{"cssr", "payload_mbyte", "e_rab_drop_rate"}

	if len(got) != len(want) {
		t.Fatalf("dapat %v, mau %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("dapat %v, mau %v", got, want)
		}
	}
}

// ---------------------------------------------------------------------------
// Validasi — gerbang keamanan sebelum renderer
// ---------------------------------------------------------------------------

func TestValidateIntent(t *testing.T) {
	cat := loadCatalog(t)

	valid := QueryIntent{
		Metrics:    []string{"cssr"},
		Dimensions: []string{"site"},
		TimeGrain:  "day",
		DateFrom:   "2023-12-01",
		DateTo:     "2023-12-31",
	}

	if err := ValidateIntent(valid, cat); err != nil {
		t.Fatalf("intent valid ditolak: %v", err)
	}

	cases := []struct {
		name   string
		mutate func(*QueryIntent)
	}{
		{"metric ngawur", func(i *QueryIntent) { i.Metrics = []string{"cssr_palsu"} }},
		{"metrics kosong", func(i *QueryIntent) { i.Metrics = nil }},
		{"metric duplikat", func(i *QueryIntent) {
			i.Metrics = []string{"cssr", "cssr"}
		}},
		// Tanggal kosong dulu lolos sampai guard dan muncul ke user sebagai
		// `parsing time "" as "2006-01-02"` — 90 detik setelah kirim.
		{"date_from kosong", func(i *QueryIntent) { i.DateFrom = "" }},
		{"date_to kosong", func(i *QueryIntent) { i.DateTo = "" }},
		{"date_from cuma spasi", func(i *QueryIntent) { i.DateFrom = "   " }},
		{"date_from bukan tanggal", func(i *QueryIntent) { i.DateFrom = "kemarin" }},
		{"date_to format salah", func(i *QueryIntent) { i.DateTo = "31/12/2023" }},
		{"date_from token belum ter-resolve", func(i *QueryIntent) { i.DateFrom = "@last_week_start" }},
		{"dimension ngawur", func(i *QueryIntent) { i.Dimensions = []string{"galaksi"} }},
		{"grain ngawur", func(i *QueryIntent) { i.TimeGrain = "hour" }},
		// Nama placeholder-nya dulu "vendor" — lalu vendor benar-benar jadi
		// filter (2026-07-30) dan test ini berhenti menguji apa pun. Pakai nama
		// yang tidak mungkin jadi kolom nyata.
		{"filter ngawur", func(i *QueryIntent) {
			i.Filters = []Filter{{Field: "filter_yang_tidak_ada", Operator: "eq", Values: []string{"X"}}}
		}},
		{"operator tidak diizinkan", func(i *QueryIntent) {
			i.Filters = []Filter{{Field: "region", Operator: "like", Values: []string{"P%"}}}
		}},
		{"filter tanpa nilai", func(i *QueryIntent) {
			i.Filters = []Filter{{Field: "region", Operator: "in", Values: nil}}
		}},
		{"order_by injeksi", func(i *QueryIntent) {
			i.OrderBy = []OrderSpec{{Field: "(select pg_sleep(10))", Dir: "asc"}}
		}},
		{"order_by metric yang tidak diminta", func(i *QueryIntent) {
			i.OrderBy = []OrderSpec{{Field: "traffic_erl", Dir: "asc"}}
		}},
		{"order_by dir ngawur", func(i *QueryIntent) {
			i.OrderBy = []OrderSpec{{Field: "cssr", Dir: "; drop table x"}}
		}},
		{"limit negatif", func(i *QueryIntent) { i.Limit = -5 }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			intent := valid
			tc.mutate(&intent)
			if err := ValidateIntent(intent, cat); err == nil {
				t.Errorf("%s: seharusnya ditolak", tc.name)
			}
		})
	}
}

// TestValidateIntent_AllowsLegitimateOrderBy memastikan pengetatan di atas
// tidak ikut memblokir pemakaian yang sah.
func TestValidateIntent_AllowsLegitimateOrderBy(t *testing.T) {
	cat := loadCatalog(t)

	intent := QueryIntent{
		Metrics:    []string{"cssr", "payload_mbyte"},
		Dimensions: []string{"cell"},
		TimeGrain:  "day",
		DateFrom:   "2023-12-01",
		DateTo:     "2023-12-31",
		OrderBy: []OrderSpec{
			{Field: "cssr", Dir: "asc"},
			{Field: "period", Dir: "desc"},
			{Field: "cell", Dir: "asc"},
			{Field: "site", Dir: "asc"}, // companion dari `cell`
		},
	}

	if err := ValidateIntent(intent, cat); err != nil {
		t.Errorf("order_by yang sah ditolak: %v", err)
	}
}
