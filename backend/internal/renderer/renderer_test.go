package renderer_test

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kpi-sql-ai/backend/internal/catalog"
	"kpi-sql-ai/backend/internal/planner"
	"kpi-sql-ai/backend/internal/renderer"
)

// -update menulis ulang file golden. Jalankan setelah perubahan renderer yang
// disengaja, lalu BACA diff-nya sebelum commit:
//
//	go test ./internal/renderer -update
var update = flag.Bool("update", false, "tulis ulang file golden SQL")

const goldenDir = "../../eval/golden_sql"

// loadCatalog memuat katalog PRODUKSI, bukan katalog sintetis.
//
// Versi sebelumnya menulis YAML tiruan ke t.TempDir(), sehingga test renderer
// tetap hijau walaupun catalog/*.yaml asli rusak — persis kasus yang paling
// perlu ketahuan.
func loadCatalog(t *testing.T) *catalog.Catalog {
	t.Helper()
	cat, err := catalog.Load("../../catalog")
	if err != nil {
		t.Fatalf("load catalog produksi: %v", err)
	}
	return cat
}

func mustRender(t *testing.T, intent planner.QueryIntent, cat *catalog.Catalog) (string, []any) {
	t.Helper()
	sql, _, args, _, err := renderer.Render(intent, cat)
	if err != nil {
		t.Fatalf("Render gagal: %v", err)
	}
	return sql, args
}

// assertGolden membandingkan SQL dengan snapshot di eval/golden_sql/<name>.sql.
func assertGolden(t *testing.T, name, sql string) {
	t.Helper()
	path := filepath.Join(goldenDir, name+".sql")

	if *update {
		if err := os.MkdirAll(goldenDir, 0o755); err != nil {
			t.Fatalf("mkdir golden: %v", err)
		}
		if err := os.WriteFile(path, []byte(sql), 0o644); err != nil {
			t.Fatalf("tulis golden: %v", err)
		}
		t.Logf("golden diperbarui: %s", path)
		return
	}

	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("baca golden %s: %v (jalankan `go test ./internal/renderer -update` untuk membuatnya)", path, err)
	}
	if got := sql; got != string(want) {
		t.Errorf("SQL berbeda dari golden %s\n--- want ---\n%s\n--- got ---\n%s", path, want, got)
	}
}

// ---------------------------------------------------------------------------
// Golden tests
// ---------------------------------------------------------------------------

func TestGoldenSQL(t *testing.T) {
	cat := loadCatalog(t)

	cases := []struct {
		name   string
		intent planner.QueryIntent
	}{
		{
			name: "ratio_product_site_daily",
			intent: planner.QueryIntent{
				Metrics:    []string{"cssr", "payload_mbyte"},
				Dimensions: []string{"site"},
				TimeGrain:  "day",
				DateFrom:   "2023-12-01",
				DateTo:     "2023-12-31",
				Filters: []planner.Filter{
					{Field: "region", Operator: "in", Values: []string{"PUMA"}},
				},
			},
		},
		{
			name: "ratio_product_site_weekly",
			intent: planner.QueryIntent{
				Metrics:    []string{"cssr", "payload_mbyte"},
				Dimensions: []string{"site"},
				TimeGrain:  "week",
				DateFrom:   "2023-12-01",
				DateTo:     "2023-12-31",
				Filters: []planner.Filter{
					{Field: "region", Operator: "in", Values: []string{"PUMA"}},
				},
			},
		},
		{
			name: "region_monthly_ordered",
			intent: planner.QueryIntent{
				Metrics:    []string{"cssr", "e_rab_drop_rate"},
				Dimensions: []string{"region"},
				TimeGrain:  "month",
				DateFrom:   "2023-10-01",
				DateTo:     "2023-12-31",
				OrderBy:    []planner.OrderSpec{{Field: "cssr", Dir: "asc"}},
				Limit:      20,
			},
		},
		{
			name: "cell_with_companions",
			intent: planner.QueryIntent{
				Metrics:    []string{"rrc_setup_sr"},
				Dimensions: []string{"cell"},
				TimeGrain:  "day",
				DateFrom:   "2023-12-01",
				DateTo:     "2023-12-07",
				Filters: []planner.Filter{
					{Field: "site_id", Operator: "in", Values: []string{"AMB002", "AMB003"}},
				},
			},
		},
		{
			name: "gauge_and_counter",
			intent: planner.QueryIntent{
				Metrics:    []string{"average_cqi", "user_dl_throughput_kbps", "traffic_erl"},
				Dimensions: []string{"site"},
				TimeGrain:  "day",
				DateFrom:   "2023-12-01",
				DateTo:     "2023-12-31",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sql, _ := mustRender(t, tc.intent, cat)
			assertGolden(t, tc.name, sql)
		})
	}
}

// ---------------------------------------------------------------------------
// P3 — invarian roll-up. Ini test terpenting di repo.
// ---------------------------------------------------------------------------

// TestRollupInvariance memastikan ekspresi metric TIDAK BERUBAH ketika grain
// atau level dimensi berubah. Yang boleh berubah hanya kolom periode, daftar
// dimensi, dan GROUP BY.
//
// Kalau test ini merah, artinya rasio berpotensi dihitung sebagai avg-of-avg
// dan seluruh alasan project ini ada sudah bocor.
func TestRollupInvariance(t *testing.T) {
	cat := loadCatalog(t)

	metrics := []string{"cssr", "rrc_setup_sr", "e_rab_drop_rate", "payload_mbyte", "cell_availability"}

	variants := []struct {
		name       string
		timeGrain  string
		dimensions []string
	}{
		{"day_cell", "day", []string{"cell"}},
		{"day_site", "day", []string{"site"}},
		{"day_region", "day", []string{"region"}},
		{"day_national", "day", nil},
		{"week_site", "week", []string{"site"}},
		{"week_region", "week", []string{"region"}},
		{"month_region", "month", []string{"region"}},
		{"month_national", "month", nil},
	}

	baseline := make(map[string]string)

	for _, v := range variants {
		intent := planner.QueryIntent{
			Metrics:    metrics,
			Dimensions: v.dimensions,
			TimeGrain:  v.timeGrain,
			DateFrom:   "2023-12-01",
			DateTo:     "2023-12-31",
		}
		sql, _ := mustRender(t, intent, cat)

		for _, m := range metrics {
			expr := extractMetricExpr(sql, m)
			if expr == "" {
				t.Fatalf("%s: ekspresi metric %q tidak ditemukan di SQL", v.name, m)
			}
			if want, seen := baseline[m]; seen {
				if expr != want {
					t.Errorf("P3 DILANGGAR — ekspresi %q berubah di varian %s\n  baseline: %s\n  dapat   : %s",
						m, v.name, want, expr)
				}
			} else {
				baseline[m] = expr
			}
		}
	}
}

// extractMetricExpr mengambil ekspresi tepat sebelum "as <metricID>".
func extractMetricExpr(sql, metricID string) string {
	for _, line := range strings.Split(sql, "\n") {
		trimmed := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(line), ","))
		if suffix := " as " + metricID; strings.HasSuffix(trimmed, suffix) {
			return strings.TrimSpace(strings.TrimSuffix(trimmed, suffix))
		}
	}
	return ""
}

// TestRatioNeverAveraged menjaga agar tidak ada avg() yang menyentuh kolom
// rasio jadi — bentuk paling umum dari pelanggaran P3.
func TestRatioNeverAveraged(t *testing.T) {
	cat := loadCatalog(t)

	intent := planner.QueryIntent{
		Metrics:    []string{"cssr", "rrc_setup_sr", "e_rab_drop_rate", "cell_availability"},
		Dimensions: []string{"region"},
		TimeGrain:  "month",
		DateFrom:   "2023-12-01",
		DateTo:     "2023-12-31",
	}
	sql, _ := mustRender(t, intent, cat)

	for _, forbidden := range []string{
		"avg(cssr", "avg(rrc_setup_sr", "avg(e_rab_drop_rate", "avg(cell_availability",
	} {
		if strings.Contains(sql, forbidden) {
			t.Errorf("P3 DILANGGAR — ditemukan %q di SQL:\n%s", forbidden, sql)
		}
	}
	if !strings.Contains(sql, "nds(sum(") {
		t.Errorf("rasio harus dirender sebagai nds(sum(...), sum(...)), dapat:\n%s", sql)
	}
}

// ---------------------------------------------------------------------------
// Keamanan
// ---------------------------------------------------------------------------

// TestOrderByRejectsInjection menutup jalur injeksi lewat order_by.field.
//
// /render dan /execute menerima intent langsung dari klien, jadi field ini
// TIDAK boleh dipercaya hanya karena biasanya berasal dari LLM ber-enum.
func TestOrderByRejectsInjection(t *testing.T) {
	cat := loadCatalog(t)

	payloads := []string{
		"(select pg_sleep(10))",
		"1; drop table network_cell",
		"cssr; delete from r11.meas_4g_daily",
		"(select version())",
		"payload_mbyte desc, (select count(*) from pg_user)",
		"nonexistent_column",
		"n.region",
	}

	for _, p := range payloads {
		t.Run(p, func(t *testing.T) {
			intent := planner.QueryIntent{
				Metrics:    []string{"cssr"},
				Dimensions: []string{"site"},
				TimeGrain:  "day",
				DateFrom:   "2023-12-01",
				DateTo:     "2023-12-31",
				OrderBy:    []planner.OrderSpec{{Field: p, Dir: "asc"}},
			}
			sql, _, _, _, err := renderer.Render(intent, cat)
			if err == nil {
				t.Errorf("order_by field %q SEHARUSNYA ditolak, tapi menghasilkan SQL:\n%s", p, sql)
			}
		})
	}
}

// TestFilterValuesAreParameterized memastikan nilai filter tidak pernah
// di-concat ke string SQL.
func TestFilterValuesAreParameterized(t *testing.T) {
	cat := loadCatalog(t)

	evil := "PUMA'; drop table network_cell; --"
	intent := planner.QueryIntent{
		Metrics:    []string{"cssr"},
		Dimensions: []string{"site"},
		TimeGrain:  "day",
		DateFrom:   "2023-12-01",
		DateTo:     "2023-12-31",
		Filters: []planner.Filter{
			{Field: "region", Operator: "in", Values: []string{evil}},
		},
	}

	sql, args := mustRender(t, intent, cat)

	if strings.Contains(sql, "drop table") {
		t.Fatalf("nilai filter bocor ke string SQL:\n%s", sql)
	}
	found := false
	for _, a := range args {
		if s, ok := a.(string); ok && s == evil {
			found = true
		}
	}
	if !found {
		t.Errorf("nilai filter harus dikirim sebagai parameter, args=%v", args)
	}
}

// TestRejectsDisallowedOperator memastikan operator dibatasi ke yang
// diizinkan filter tersebut di catalog.
func TestRejectsDisallowedOperator(t *testing.T) {
	cat := loadCatalog(t)

	intent := planner.QueryIntent{
		Metrics:    []string{"cssr"},
		Dimensions: []string{"site"},
		TimeGrain:  "day",
		DateFrom:   "2023-12-01",
		DateTo:     "2023-12-31",
		Filters: []planner.Filter{
			// filters.yaml: region hanya mengizinkan eq/in/not_in.
			{Field: "region", Operator: "like", Values: []string{"PU%"}},
		},
	}

	if _, _, _, _, err := renderer.Render(intent, cat); err == nil {
		t.Error("operator `like` pada filter region seharusnya ditolak")
	}
}

// ---------------------------------------------------------------------------
// Regresi
// ---------------------------------------------------------------------------

// TestDimensionDedup: `cell` membawa companion `site`, jadi intent [cell, site]
// dulu meng-emit n.site_id dua kali.
func TestDimensionDedup(t *testing.T) {
	cat := loadCatalog(t)

	intent := planner.QueryIntent{
		Metrics:    []string{"payload_mbyte"},
		Dimensions: []string{"cell", "site"},
		TimeGrain:  "day",
		DateFrom:   "2023-12-01",
		DateTo:     "2023-12-07",
	}
	sql, _ := mustRender(t, intent, cat)

	// Periksa klausa SELECT saja — GROUP BY dan ORDER BY memang mengulang
	// kolom yang sama, dan itu benar.
	selectClause := sql
	if idx := strings.Index(sql, "\nfrom "); idx != -1 {
		selectClause = sql[:idx]
	}
	if n := strings.Count(selectClause, "n.site_id"); n != 1 {
		t.Errorf("n.site_id muncul %d kali di SELECT, harusnya 1:\n%s", n, sql)
	}
}

// TestFromClauseHasTableAlias: alias tabel sempat hilang dari FROM, sehingga
// setiap m.date dan kondisi join gagal di Postgres.
func TestFromClauseHasTableAlias(t *testing.T) {
	cat := loadCatalog(t)

	intent := planner.QueryIntent{
		Metrics:    []string{"payload_mbyte"},
		Dimensions: []string{"site"},
		TimeGrain:  "day",
		DateFrom:   "2023-12-01",
		DateTo:     "2023-12-07",
	}
	sql, _ := mustRender(t, intent, cat)

	if !strings.Contains(sql, "from public.meas_4g_daily m") {
		t.Errorf("FROM harus menyertakan alias tabel:\n%s", sql)
	}
}

// TestEmptyFilterValuesRejected: filter tanpa nilai dulu menghasilkan klausa
// kosong yang bikin SQL berakhir dengan "and " menggantung.
func TestEmptyFilterValuesRejected(t *testing.T) {
	cat := loadCatalog(t)

	intent := planner.QueryIntent{
		Metrics:    []string{"cssr"},
		Dimensions: []string{"site"},
		TimeGrain:  "day",
		DateFrom:   "2023-12-01",
		DateTo:     "2023-12-31",
		Filters: []planner.Filter{
			{Field: "region", Operator: "in", Values: []string{}},
		},
	}

	sql, _, _, _, err := renderer.Render(intent, cat)
	if err == nil {
		t.Errorf("filter tanpa nilai seharusnya ditolak, dapat SQL:\n%s", sql)
	}
	if strings.Contains(sql, "and \n") || strings.HasSuffix(strings.TrimSpace(sql), "and") {
		t.Errorf("SQL punya klausa AND menggantung:\n%s", sql)
	}
}

// TestDefaultOrderBy: tanpa order_by eksplisit, hasil tetap terurut stabil.
func TestDefaultOrderBy(t *testing.T) {
	cat := loadCatalog(t)

	intent := planner.QueryIntent{
		Metrics:    []string{"payload_mbyte"},
		Dimensions: []string{"site"},
		TimeGrain:  "week",
		DateFrom:   "2023-12-01",
		DateTo:     "2023-12-31",
	}
	sql, _ := mustRender(t, intent, cat)

	if !strings.Contains(sql, "order by") {
		t.Errorf("SQL harus punya ORDER BY default:\n%s", sql)
	}
}

// ---------------------------------------------------------------------------
// Penolakan yang benar
// ---------------------------------------------------------------------------

func TestRenderRejects(t *testing.T) {
	cat := loadCatalog(t)

	base := func() planner.QueryIntent {
		return planner.QueryIntent{
			Metrics:    []string{"cssr"},
			Dimensions: []string{"site"},
			TimeGrain:  "day",
			DateFrom:   "2023-12-01",
			DateTo:     "2023-12-31",
		}
	}

	cases := []struct {
		name   string
		mutate func(*planner.QueryIntent)
	}{
		{"metric tidak dikenal", func(i *planner.QueryIntent) { i.Metrics = []string{"metric_ngawur"} }},
		{"metrics kosong", func(i *planner.QueryIntent) { i.Metrics = nil }},
		{"dimension tidak dikenal", func(i *planner.QueryIntent) { i.Dimensions = []string{"planet"} }},
		{"grain tidak valid", func(i *planner.QueryIntent) { i.TimeGrain = "hour" }},
		// Bukan "vendor": sejak 2026-07-30 vendor adalah filter yang SAH, jadi
		// memakainya di sini membuat test lulus tanpa menguji penolakan.
		{"filter tidak dikenal", func(i *planner.QueryIntent) {
			i.Filters = []planner.Filter{{Field: "filter_yang_tidak_ada", Operator: "eq", Values: []string{"X"}}}
		}},
		{"dimension selectable_only", func(i *planner.QueryIntent) { i.Dimensions = []string{"cell_name"} }},
		{"limit negatif", func(i *planner.QueryIntent) { i.Limit = -1 }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			intent := base()
			tc.mutate(&intent)
			if _, _, _, _, err := renderer.Render(intent, cat); err == nil {
				t.Errorf("%s: seharusnya ditolak", tc.name)
			}
		})
	}
}
