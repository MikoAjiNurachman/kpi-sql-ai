package renderer_test

import (
	"strings"
	"testing"

	"kpi-sql-ai/backend/internal/planner"
	"kpi-sql-ai/backend/internal/renderer"
)

// Dimensi tambahan dari network_cell (feedback client 2026-07-30).
//
// Yang dijaga di sini bukan "kolomnya ada di YAML" — itu sudah dijamin loader —
// tapi bahwa tiap dimensi baru benar-benar sampai ke SELECT *dan* GROUP BY
// dengan nama kolom yang persis. Dimensi yang masuk SELECT tapi bolos dari
// GROUP BY adalah SQL yang gagal di database, bukan sekadar hasil yang salah.

func baseIntent(dims ...string) planner.QueryIntent {
	return planner.QueryIntent{
		Metrics:    []string{"cell_availability"},
		Dimensions: dims,
		TimeGrain:  "day",
		DateFrom:   "2023-12-01",
		DateTo:     "2023-12-31",
	}
}

func TestNewNetworkCellDimensions(t *testing.T) {
	cat := loadCatalog(t)

	cases := []struct {
		dim    string
		column string
	}{
		{"site_name", "n.site_name"},
		{"managedelement_name", "n.managedelement_name"},
		{"subnetwork_name", "n.subnetwork_name"},
		{"band", "n.band"},
		{"sector", "n.sector"},
		{"vendor", "n.vendor"},
	}

	for _, tc := range cases {
		t.Run(tc.dim, func(t *testing.T) {
			sql, _ := mustRender(t, baseIntent(tc.dim), cat)

			selectPart, groupPart := splitOnGroupBy(t, sql)
			if !strings.Contains(selectPart, tc.column) {
				t.Errorf("kolom %s tidak ada di SELECT:\n%s", tc.column, sql)
			}
			if !strings.Contains(groupPart, tc.column) {
				t.Errorf("kolom %s tidak ada di GROUP BY — SQL ini akan ditolak Postgres:\n%s", tc.column, sql)
			}
			// Semua dimensi baru hidup di tabel network_cell, jadi join-nya wajib
			// terbawa. Tanpa ini setiap referensi n.<kolom> gagal dengan
			// "missing FROM-clause entry for table n".
			if !strings.Contains(sql, "join network_cell n") {
				t.Errorf("join network_cell tidak terbawa oleh dimensi %s:\n%s", tc.dim, sql)
			}
		})
	}
}

// TestSiteGroupingUnchanged adalah alasan `site_name` TIDAK dijadikan companion
// dari `site`.
//
// Diukur di DB CLIENT lewat cmd/dbprobe: site_id sendiri menghasilkan 17.780
// grup, (site_id, site_name) menghasilkan 52.367 — nyaris 3x. Kalau site_name
// ikut otomatis, setiap query "per site" yang sudah ada pecah jadi lebih banyak
// baris — angka berubah tanpa ada yang meminta, dan gate M2 (1197 sel identik
// dengan query manual client) tidak lagi berlaku.
func TestSiteGroupingUnchanged(t *testing.T) {
	cat := loadCatalog(t)
	sql, _ := mustRender(t, baseIntent("site"), cat)

	if strings.Contains(sql, "n.site_name") {
		t.Errorf("group by site ikut membawa n.site_name — jumlah baris hasil berubah:\n%s", sql)
	}
	if !strings.Contains(sql, "n.site_id") {
		t.Errorf("group by site kehilangan n.site_id:\n%s", sql)
	}
}

// TestSectorAliasTidakGanda menjaga hasil keputusan 2026-07-30: alias "sector"
// dan "per sector" milik dimensi `sector` (kolom n.sector), bukan `cell`.
//
// Loader hanya memvalidasi tabrakan alias antar METRIC, jadi duplikat di
// dimensi/filter lolos boot tanpa suara dan baru terasa sebagai retrieval yang
// memilih item yang salah. Test ini yang menangkapnya.
func TestSectorAliasTidakGanda(t *testing.T) {
	cat := loadCatalog(t)

	for _, alias := range []string{"sector", "per sector"} {
		var pemilik []string
		for id, d := range cat.Dimensions {
			for _, a := range d.Aliases {
				if strings.EqualFold(strings.TrimSpace(a), alias) {
					pemilik = append(pemilik, id)
				}
			}
		}
		if len(pemilik) != 1 {
			t.Errorf("alias %q dipakai %d dimensi (%v) — harus tepat satu", alias, len(pemilik), pemilik)
			continue
		}
		if pemilik[0] != "sector" {
			t.Errorf("alias %q dimiliki dimensi %q, seharusnya \"sector\"", alias, pemilik[0])
		}
	}

	if dim, ok := cat.DimensionByID("sector"); !ok || dim.Column != "n.sector" {
		t.Errorf("dimensi sector = %+v, mau column n.sector", dim)
	}
}

// TestAliasTidakBentrok menggeneralkan test di atas ke SELURUH katalog.
//
// `catalog.Load` cuma memvalidasi tabrakan alias antar METRIC (validasi #5).
// Dimensi dan filter tidak diperiksa sama sekali, jadi dua dimensi berbeda bisa
// mengklaim alias yang sama dan boot tetap sukses tanpa suara — yang terjadi
// cuma retrieval memilih item yang salah, kadang-kadang, tergantung skor.
// Kasus `sector` (dulu milik `cell` sekaligus kolomnya sendiri) sampai ke
// produksi lewat celah ini.
//
// Alias yang sama BOLEH dipakai lintas tipe (dimensi `region` dan filter
// `region` memang sengaja sama) — yang dilarang cuma di dalam tipe yang sama.
func TestAliasTidakBentrok(t *testing.T) {
	cat := loadCatalog(t)

	t.Run("dimensi", func(t *testing.T) {
		pemilik := map[string]string{}
		for id, d := range cat.Dimensions {
			for _, a := range d.Aliases {
				norm := strings.ToLower(strings.TrimSpace(a))
				if lain, ada := pemilik[norm]; ada && lain != id {
					t.Errorf("alias %q diklaim dimensi %q DAN %q", norm, lain, id)
					continue
				}
				pemilik[norm] = id
			}
		}
	})

	t.Run("filter", func(t *testing.T) {
		pemilik := map[string]string{}
		for id, f := range cat.Filters {
			for _, a := range f.Aliases {
				norm := strings.ToLower(strings.TrimSpace(a))
				if lain, ada := pemilik[norm]; ada && lain != id {
					t.Errorf("alias %q diklaim filter %q DAN %q", norm, lain, id)
					continue
				}
				pemilik[norm] = id
			}
		}
	})

	// Label ikut ditokenisasi keyword search dengan bobot 2x — lebih berat dari
	// alias (1.5x). Label yang identik antar dua dimensi berarti dua item selalu
	// bersaing dengan skor yang sama.
	t.Run("label dimensi unik", func(t *testing.T) {
		pemilik := map[string]string{}
		for id, d := range cat.Dimensions {
			norm := strings.ToLower(strings.TrimSpace(d.Label))
			if norm == "" {
				t.Errorf("dimensi %q tidak punya label", id)
				continue
			}
			if lain, ada := pemilik[norm]; ada {
				t.Errorf("label %q dipakai dimensi %q DAN %q", d.Label, lain, id)
				continue
			}
			pemilik[norm] = id
		}
	})
}

// TestNewFiltersParameterized memastikan filter baru tetap mengikuti guardrail
// #8: nilainya jadi $n di SQL yang dieksekusi, dan baru muncul sebagai literal
// di sql_display.
func TestNewFiltersParameterized(t *testing.T) {
	cat := loadCatalog(t)

	intent := baseIntent("site")
	intent.Filters = []planner.Filter{
		{Field: "band", Operator: "in", Values: []string{"LTE1800", "LTE2100"}},
		{Field: "vendor", Operator: "eq", Values: []string{"ZTE"}},
		{Field: "subnetwork_name", Operator: "like", Values: []string{"RTPO MAKASSAR%"}},
	}

	sql, display, args, _, err := renderer.Render(intent, cat)
	if err != nil {
		t.Fatalf("Render gagal: %v", err)
	}

	// Kolomnya identifier dari katalog -> boleh ada di string SQL.
	for _, col := range []string{"n.band", "n.vendor", "n.subnetwork_name"} {
		if !strings.Contains(sql, col) {
			t.Errorf("filter tidak menghasilkan kondisi untuk %s:\n%s", col, sql)
		}
	}
	// Nilainya TIDAK BOLEH ada di string SQL yang dieksekusi.
	for _, nilai := range []string{"LTE1800", "LTE2100", "ZTE", "RTPO MAKASSAR"} {
		if strings.Contains(sql, nilai) {
			t.Errorf("nilai %q tersisip langsung ke SQL yang dieksekusi:\n%s", nilai, sql)
		}
		if !strings.Contains(display, nilai) {
			t.Errorf("nilai %q tidak muncul di sql_display:\n%s", nilai, display)
		}
	}
	// 2 tanggal + 2 band + 1 vendor + 1 subnetwork.
	if len(args) != 6 {
		t.Errorf("args = %d (%v), mau 6", len(args), args)
	}
}

// TestGoldenBandSectorPerSite mengunci bentuk SQL untuk kombinasi yang paling
// mungkin dipakai client dari kolom baru: KPI per site, dipotong band & sector.
func TestGoldenBandSectorPerSite(t *testing.T) {
	cat := loadCatalog(t)

	intent := planner.QueryIntent{
		Metrics:    []string{"cell_availability", "payload_mbyte"},
		Dimensions: []string{"site", "band", "sector"},
		TimeGrain:  "day",
		DateFrom:   "2023-12-01",
		DateTo:     "2023-12-31",
		Filters: []planner.Filter{
			{Field: "region", Operator: "eq", Values: []string{"SULAWESI"}},
		},
		Limit: 5000,
	}

	sql, _ := mustRender(t, intent, cat)
	assertGolden(t, "band_sector_per_site", sql)
}

// splitOnGroupBy memotong SQL di klausa GROUP BY supaya SELECT dan GROUP BY
// bisa diperiksa terpisah — memeriksa keduanya lewat satu strings.Contains atas
// seluruh SQL akan lolos walaupun kolomnya cuma hadir di salah satu.
func splitOnGroupBy(t *testing.T, sql string) (selectPart, groupPart string) {
	t.Helper()
	idx := strings.Index(sql, "group by")
	if idx < 0 {
		t.Fatalf("SQL tanpa GROUP BY:\n%s", sql)
	}
	return sql[:idx], sql[idx:]
}
