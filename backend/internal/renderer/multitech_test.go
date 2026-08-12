package renderer_test

import (
	"strings"
	"testing"

	"kpi-sql-ai/backend/internal/catalog"
	"kpi-sql-ai/backend/internal/planner"
	"kpi-sql-ai/backend/internal/renderer"
)

// Katalog multi-teknologi (2026-07-30): meas_2g_daily, meas_4g_daily,
// meas_5g_daily. Yang dijaga di file ini adalah hal-hal yang baru bisa rusak
// SETELAH ada lebih dari satu tabel fakta.

// TestSetiapMetricBisaDirender menjalankan Render untuk SETIAP metric di
// katalog, terhadap tabelnya sendiri.
//
// Ini jaring pengaman paling murah yang ada: metric baru yang salah tulis nama
// kolom, salah kind, atau menunjuk tabel yang tidak punya grain yang diminta
// akan lolos `catalog.Load` (loader tidak tahu SQL) dan baru meledak saat user
// pertama menanyakannya. Di sini semuanya dicoba sekaligus.
func TestSetiapMetricBisaDirender(t *testing.T) {
	cat := loadCatalog(t)

	if len(cat.Metrics) < 40 {
		t.Fatalf("katalog cuma punya %d metric — 2G/5G kelihatannya tidak termuat", len(cat.Metrics))
	}

	for id, m := range cat.Metrics {
		t.Run(id, func(t *testing.T) {
			intent := planner.QueryIntent{
				Metrics:    []string{id},
				Dimensions: []string{"site"},
				TimeGrain:  "day",
				DateFrom:   "2026-06-01",
				DateTo:     "2026-06-02",
			}
			sql, display, args, _, err := renderer.Render(intent, cat)
			if err != nil {
				t.Fatalf("metric %q (tabel %s) gagal dirender: %v", id, m.Table, err)
			}

			// Tabel fakta yang benar yang dipakai — bukan sekadar "ada SQL".
			tbl, ok := cat.TableByID(m.Table)
			if !ok {
				t.Fatalf("metric %q menunjuk tabel %q yang tidak ada", id, m.Table)
			}
			if !strings.Contains(sql, tbl.SQL) {
				t.Errorf("metric %q dirender tanpa tabel %s:\n%s", id, tbl.SQL, sql)
			}
			if !strings.Contains(sql, " as "+id) {
				t.Errorf("metric %q tidak punya alias kolom bernama ID-nya:\n%s", id, sql)
			}
			if len(args) < 2 {
				t.Errorf("metric %q: args = %v, minimal ada dua tanggal", id, args)
			}
			if strings.Contains(display, "$1") {
				t.Errorf("metric %q: sql_display masih memuat $1", id)
			}
		})
	}
}

// TestRollupInvarianSemuaTeknologi memperluas invarian inti produk (P3) ke
// tabel 2G dan 5G.
//
// Ekspresi metric WAJIB byte-identical antar grain dan antar level. Kalau naik
// ke weekly/monthly mengubah ekspresinya, artinya rasio sedang di-rata-rata
// dan angkanya salah — dan itu tidak akan terlihat sebagai error, hanya sebagai
// angka yang beda dari hitungan manual client.
func TestRollupInvarianSemuaTeknologi(t *testing.T) {
	cat := loadCatalog(t)

	// Satu rasio per teknologi, plus satu counter.
	for _, id := range []string{
		"cell_availability",      // 4G ratio
		"tch_availability_2g",    // 2G ratio
		"nr_mobility_5g",         // 5G ratio
		"tch_blocking_2g",        // 2G ratio dengan typo kolom denum_tch_blok
		"user_dl_throughput_5g",  // 5G ratio non-persen
		"payload_mbyte_2g",       // 2G counter
	} {
		t.Run(id, func(t *testing.T) {
			var ref string
			for _, grain := range []string{"day", "week", "month"} {
				for _, dims := range [][]string{
					{"cell"}, {"site"}, {"region"}, {}, {"band"},
				} {
					intent := planner.QueryIntent{
						Metrics:    []string{id},
						Dimensions: dims,
						TimeGrain:  grain,
						DateFrom:   "2026-06-01",
						DateTo:     "2026-06-02",
					}
					sql, _ := mustRender(t, intent, cat)
					expr := extractMetricExpr(sql, id)
					if expr == "" {
						t.Fatalf("ekspresi metric %q tidak ketemu di SQL grain=%s dims=%v:\n%s",
							id, grain, dims, sql)
					}
					if ref == "" {
						ref = expr
						continue
					}
					if expr != ref {
						t.Errorf("ekspresi %q berubah di grain=%s dims=%v:\n  ref: %s\n  got: %s",
							id, grain, dims, ref, expr)
					}
				}
			}
		})
	}
}

// TestCrossTechUnion — metric lintas teknologi sekarang DIRENDER sebagai UNION
// ALL, bukan ditolak (perubahan 2026-08-01, permintaan user).
func TestCrossTechUnion(t *testing.T) {
	cat := loadCatalog(t)

	intent := planner.QueryIntent{
		Metrics:    []string{"payload_mbyte", "payload_mbyte_2g", "payload_mbyte_5g"},
		Dimensions: []string{"region"},
		TimeGrain:  "day",
		DateFrom:   "2026-06-01",
		DateTo:     "2026-06-02",
	}
	sql, display, args, _, err := renderer.Render(intent, cat)
	if err != nil {
		t.Fatalf("query gabungan gagal dirender: %v", err)
	}

	// Tiga cabang, dua penyambung.
	if n := strings.Count(sql, "union all"); n != 2 {
		t.Errorf("jumlah `union all` = %d, mau 2:\n%s", n, sql)
	}
	for _, tbl := range []string{"public.meas_2g_daily", "public.meas_4g_daily", "public.meas_5g_daily"} {
		if !strings.Contains(sql, tbl) {
			t.Errorf("cabang %s tidak ada:\n%s", tbl, sql)
		}
	}
	for _, lit := range []string{"'2G' as tech", "'4G' as tech", "'5G' as tech"} {
		if !strings.Contains(sql, lit) {
			t.Errorf("penanda %s tidak ada:\n%s", lit, sql)
		}
	}

	// Kolom keluaran dinamai FAMILY dan sama di semua cabang — ini syarat UNION
	// bisa jalan sama sekali.
	if n := strings.Count(sql, " as payload\n"); n != 3 {
		t.Errorf("kolom `payload` muncul %dx, mau 3 (satu per cabang):\n%s", n, sql)
	}
	// ID metric asli TIDAK boleh jadi nama kolom — kalau iya, kolom antar
	// cabang punya nama berbeda dan hasilnya tidak sejajar.
	for _, id := range []string{"as payload_mbyte_2g", "as payload_mbyte_5g"} {
		if strings.Contains(sql, id) {
			t.Errorf("kolom keluaran masih memakai ID metric (%q):\n%s", id, sql)
		}
	}

	// ORDER BY dan LIMIT tepat satu, di luar cabang.
	if n := strings.Count(sql, "order by"); n != 1 {
		t.Errorf("`order by` muncul %dx, mau 1 (di luar union):\n%s", n, sql)
	}
	if n := strings.Count(sql, "limit "); n != 1 {
		t.Errorf("`limit` muncul %dx, mau 1:\n%s", n, sql)
	}

	// Parameter dipakai ULANG antar cabang, tidak berlipat. Tiga cabang dengan
	// args terpisah akan menghasilkan 6 argumen tanggal, dan $5/$6 tidak akan
	// pernah punya nilai.
	if len(args) != 2 {
		t.Errorf("args = %d (%v), mau 2 — tanggal harus dipakai ulang di semua cabang", len(args), args)
	}
	if n := strings.Count(sql, "between $1 and $2"); n != 3 {
		t.Errorf("`between $1 and $2` muncul %dx, mau 3 (tiap cabang merujuk argumen yang sama)", n)
	}
	if strings.Contains(display, "$1") {
		t.Errorf("sql_display masih memuat $1:\n%s", display)
	}
}

// TestGoldenUnion mengunci bentuk SQL gabungan.
//
// Golden-nya sudah DIEKSEKUSI ke DB client 2026-08-01: 22 baris, satu per
// (tanggal, region, tech), dengan 4G >> 5G >> 2G. Region USO tidak punya baris
// 5G — itu kenyataan datanya, bukan cacat query.
func TestGoldenUnion(t *testing.T) {
	cat := loadCatalog(t)

	intent := planner.QueryIntent{
		Metrics:    []string{"payload_mbyte_2g", "payload_mbyte", "payload_mbyte_5g"},
		Dimensions: []string{"region"},
		TimeGrain:  "day",
		DateFrom:   "2026-06-01",
		DateTo:     "2026-06-02",
		Limit:      5000,
	}
	sql, _ := mustRender(t, intent, cat)
	assertGolden(t, "union_payload_3tech_region", sql)
}

// TestCrossTechMelengkapiGrid — user cukup menyebut satu KPI per teknologi;
// sisanya dilengkapi supaya tiap cabang punya kolom yang sama.
func TestCrossTechMelengkapiGrid(t *testing.T) {
	cat := loadCatalog(t)

	// payload disebut untuk 4G saja, availability untuk 2G saja.
	intent := planner.QueryIntent{
		Metrics:    []string{"payload_mbyte", "tch_availability_2g"},
		Dimensions: []string{"region"},
		TimeGrain:  "day",
		DateFrom:   "2026-06-01",
		DateTo:     "2026-06-02",
	}
	sql, _, _, _, err := renderer.Render(intent, cat)
	if err != nil {
		t.Fatalf("gagal dirender: %v", err)
	}

	// Dua cabang, masing-masing punya KEDUA kolom.
	if n := strings.Count(sql, " as payload\n"); n != 2 {
		t.Errorf("kolom payload muncul %dx, mau 2:\n%s", n, sql)
	}
	if n := strings.Count(sql, " as availability\n"); n != 2 {
		t.Errorf("kolom availability muncul %dx, mau 2:\n%s", n, sql)
	}
	// Cabang 4G harus memakai metric availability MILIK 4G.
	if !strings.Contains(sql, "cell_availability_num") {
		t.Errorf("cabang 4G tidak memakai ekspresi cell_availability:\n%s", sql)
	}
	// Cabang 2G harus memakai punya 2G.
	if !strings.Contains(sql, "num_tch_availability") {
		t.Errorf("cabang 2G tidak memakai ekspresi tch_availability_2g:\n%s", sql)
	}
}

// TestFamilyPadananLengkap mengunci padanan lintas teknologi yang HARUS ada.
//
// User melaporkan 2026-08-01: "beberapa field 5g ngga ter padan ketika case nya
// union data". Metric 5G yang sebenarnya punya padanan 4G tapi lupa diberi
// family akan ditolak dari query gabungan dengan pesan "belum punya padanan" —
// padahal padanannya ada. Daftar ini yang menahannya.
func TestFamilyPadananLengkap(t *testing.T) {
	cat := loadCatalog(t)

	// {family: metric per teknologi yang WAJIB ada}
	wajib := map[string][]string{
		"payload":            {"payload_mbyte", "payload_mbyte_2g", "payload_mbyte_5g"},
		"availability":       {"cell_availability", "tch_availability_2g", "availability_5g"},
		"handover_sr":        {"ifho_sr", "hosr_2g", "nr_mobility_5g"},
		"drop_rate":          {"e_rab_drop_rate", "tch_drop_rate_2g"},
		"dl_prb_utilization": {"dl_prb_utilization", "dl_prb_utilization_5g"},
		"accessibility":      {"cssr", "sn_setup_sr_5g"},
		"cqi":                {"average_cqi", "average_cqi_5g"},
		"dl_payload":         {"dl_traffic_volume_mbyte", "dl_payload_mbyte_5g"},
		"ul_payload":         {"ul_traffic_volume_mbyte", "ul_payload_mbyte_5g"},
		"max_rrc_user":       {"max_rrc_user", "max_rrc_user_5g"},
	}

	for fam, ids := range wajib {
		t.Run(fam, func(t *testing.T) {
			for _, id := range ids {
				m, ok := cat.MetricByID(id)
				if !ok {
					t.Errorf("metric %q tidak ada di catalog", id)
					continue
				}
				if m.Family != fam {
					t.Errorf("metric %q family = %q, mau %q", id, m.Family, fam)
				}
			}
			// Anggota family HARUS bisa benar-benar digabung, bukan cuma
			// bertanda sama.
			if len(ids) < 2 {
				return
			}
			intent := planner.QueryIntent{
				Metrics:    ids,
				Dimensions: []string{"region"},
				TimeGrain:  "day",
				DateFrom:   "2026-06-01",
				DateTo:     "2026-06-02",
			}
			sql, _, _, _, err := renderer.Render(intent, cat)
			if err != nil {
				t.Fatalf("family %q tidak bisa digabung: %v", fam, err)
			}
			if n := strings.Count(sql, " as "+fam+"\n"); n != len(ids) {
				t.Errorf("kolom %q muncul %dx, mau %d (satu per cabang):\n%s", fam, n, len(ids), sql)
			}
		})
	}
}

// TestFamilyTidakLengkapDiisiNull mengunci perilaku baru (2026-08-03).
//
// Dulu satu padanan yang hilang membatalkan SELURUH query gabungan. User yang
// minta payload + availability + PRB untuk 2G/4G/5G tidak mendapat apa pun
// hanya karena PRB tidak ada di 2G — padahal dua KPI lainnya lengkap.
//
// Sekarang kolomnya tetap keluar, diisi NULL, dan user diberi tahu. Dua hal
// yang sama pentingnya:
//   - NULL harus BERTIPE (cast as numeric). NULL telanjang bertipe text di
//     Postgres, dan UNION text vs numeric gagal dengan pesan yang menyesatkan.
//   - Warning WAJIB ada. Kolom NULL gampang dibaca sebagai "nol"/"tidak ada
//     trafik", padahal artinya "KPI ini tidak ada di teknologi itu".
func TestFamilyTidakLengkapDiisiNull(t *testing.T) {
	cat := loadCatalog(t)

	// drop_rate ada di 2G dan 4G, TIDAK ada di 5G.
	intent := planner.QueryIntent{
		Metrics:    []string{"e_rab_drop_rate", "payload_mbyte_5g"},
		Dimensions: []string{"region"},
		TimeGrain:  "day",
		DateFrom:   "2026-06-01",
		DateTo:     "2026-06-02",
	}

	sql, _, _, warnings, err := renderer.Render(intent, cat)
	if err != nil {
		t.Fatalf("seharusnya berhasil dengan NULL, malah gagal: %v", err)
	}

	if !strings.Contains(sql, "cast(null as numeric) as drop_rate") {
		t.Errorf("cabang 5G tidak mengisi drop_rate dengan NULL bertipe:\n%s", sql)
	}

	// Jumlah kolom per cabang harus tetap sama — itu syarat UNION.
	for _, fam := range []string{"drop_rate", "payload"} {
		if n := strings.Count(sql, " as "+fam+"\n"); n != 2 {
			t.Errorf("kolom %q muncul %dx, mau 2 (satu per cabang):\n%s", fam, n, sql)
		}
	}

	joined := strings.Join(warnings, " | ")
	if !strings.Contains(joined, "NULL") || !strings.Contains(joined, "drop_rate") {
		t.Errorf("user tidak diberi tahu soal kolom NULL. warnings: %v", warnings)
	}
}

// TestCrossTechDitolak — yang masih HARUS gagal, dan pesannya harus bisa
// ditindaklanjuti user.
func TestCrossTechDitolak(t *testing.T) {
	cat := loadCatalog(t)

	cases := []struct {
		nama    string
		metrics []string
		mauSebut string
	}{
		{
			// user_dl_throughput_kbps (4G, kbps) sengaja tanpa family: padanan
			// 5G-nya bersatuan Mbps.
			nama:     "metric tanpa family",
			metrics:  []string{"user_dl_throughput_kbps", "payload_mbyte_5g"},
			mauSebut: "user_dl_throughput_kbps",
		},
		// CATATAN: "family tidak lengkap di satu teknologi" DULU ada di sini.
		// Dipindah ke TestFamilyTidakLengkapDiisiNull — sejak 2026-08-03 kasus
		// itu tidak lagi ditolak, melainkan dirender NULL disertai warning.
	}

	for _, tc := range cases {
		t.Run(tc.nama, func(t *testing.T) {
			intent := planner.QueryIntent{
				Metrics:    tc.metrics,
				Dimensions: []string{"region"},
				TimeGrain:  "day",
				DateFrom:   "2026-06-01",
				DateTo:     "2026-06-02",
			}
			_, _, _, _, err := renderer.Render(intent, cat)
			if err == nil {
				t.Fatalf("%v seharusnya ditolak", tc.metrics)
			}
			if !strings.Contains(err.Error(), tc.mauSebut) {
				t.Errorf("pesan tidak menyebut %q: %v", tc.mauSebut, err)
			}
			if strings.Contains(err.Error(), "cross-table unsupported") {
				t.Errorf("pesan masih pakai teks teknis lama: %v", err)
			}
		})
	}
}

// TestSatuTeknologiPerTabel menjaga agar tiap metric benar-benar tinggal di
// tabel yang cocok dengan sufiks ID-nya.
//
// Sufiks `_2g`/`_5g` itu satu-satunya petunjuk yang dilihat user (dan model)
// soal metric mana yang boleh digabung. Kalau sufiks dan tabel menyimpang,
// petunjuk itu jadi jebakan.
func TestSatuTeknologiPerTabel(t *testing.T) {
	cat := loadCatalog(t)

	for id, m := range cat.Metrics {
		var mau string
		switch {
		case strings.HasSuffix(id, "_2g"):
			mau = "meas_2g_daily"
		case strings.HasSuffix(id, "_5g"):
			mau = "meas_5g_daily"
		default:
			// Tanpa sufiks = metric 4G incumbent.
			mau = "meas_4g_daily"
		}
		if m.Table != mau {
			t.Errorf("metric %q ada di tabel %q, sufiks ID-nya menjanjikan %q",
				id, m.Table, mau)
		}
	}
}

// TestGrainDidukungSemuaTabel — guard.ValidateDateRange membaca max_range_days
// per tabel. Tabel baru yang lupa mengisinya akan jatuh ke default diam-diam.
func TestGrainDidukungSemuaTabel(t *testing.T) {
	cat := loadCatalog(t)

	for id, tbl := range cat.Tables {
		// "day" wajib ada di SEMUA tabel: itu grain default intent, dan tabel
		// tanpa day tidak akan pernah terpilih.
		if !punyaGrain(tbl, "day") {
			t.Errorf("tabel %q tidak mendukung grain \"day\"", id)
		}
		if len(tbl.Grains) == 0 {
			t.Errorf("tabel %q: grains kosong", id)
		}

		// Invarian yang benar-benar dijaga test ini: setiap grain yang DIKLAIM
		// tabel punya max_range_days-nya sendiri. Daftarnya diambil dari
		// tbl.Grains, bukan dipatok [day week month].
		//
		// Dulu dipatok, dan itu benar selama semua tabel daily. Sejak varian
		// hourly masuk (2026-08-04) patokan itu salah: hourly sengaja cuma
		// [hour day]. Menuntutnya mendukung month berarti mendorong user
		// menembak tabel 24x lebih besar untuk jawaban yang identik dengan
		// tabel daily — itu footgun, bukan fitur yang hilang.
		for _, grain := range tbl.Grains {
			if _, ok := tbl.MaxRangeDays[grain]; !ok {
				t.Errorf("tabel %q tidak punya max_range_days untuk grain %q — guard jatuh ke default", id, grain)
			}
		}
		if tbl.TimeColumn == "" || tbl.Alias == "" {
			t.Errorf("tabel %q: time_column/alias kosong (%+v)", id, tbl)
		}
	}
}

// TestGolden2G / TestGolden5G mengunci bentuk SQL per teknologi.
//
// Dua-duanya sudah DIEKSEKUSI ke DB client (bukan cuma dirender) pada
// 2026-07-30 dan mengembalikan angka yang wajar — 2G: availability 0.9747,
// drop 0.0061; 5G: nr_mobility 0.9960, user DL 47.7 Mbps.
func TestGolden2G(t *testing.T) {
	cat := loadCatalog(t)
	intent := planner.QueryIntent{
		Metrics:    []string{"tch_availability_2g", "tch_drop_rate_2g", "tch_blocking_2g", "tch_traffic_erl_2g"},
		Dimensions: []string{"region"},
		TimeGrain:  "day",
		DateFrom:   "2026-06-01",
		DateTo:     "2026-06-02",
		Limit:      5000,
	}
	sql, _ := mustRender(t, intent, cat)

	// Typo skema client harus bertahan di golden — inilah tempat yang paling
	// mungkin "diperbaiki" orang lain tanpa sadar.
	if !strings.Contains(sql, "sum(denum_tch_blok)") {
		t.Errorf("denum_tch_blok (typo asli skema client) hilang dari SQL:\n%s", sql)
	}
	assertGolden(t, "tech_2g_region_daily", sql)
}

func TestGolden5G(t *testing.T) {
	cat := loadCatalog(t)
	intent := planner.QueryIntent{
		Metrics:    []string{"nr_mobility_5g", "user_dl_throughput_5g", "dl_prb_utilization_5g", "payload_mbyte_5g"},
		Dimensions: []string{"region", "band"},
		TimeGrain:  "month",
		DateFrom:   "2026-06-01",
		DateTo:     "2026-06-30",
		Limit:      5000,
	}
	sql, _ := mustRender(t, intent, cat)
	assertGolden(t, "tech_5g_region_band_monthly", sql)
}

func punyaGrain(t catalog.Table, grain string) bool {
	for _, g := range t.Grains {
		if g == grain {
			return true
		}
	}
	return false
}
