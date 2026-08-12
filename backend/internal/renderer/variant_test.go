package renderer_test

import (
	"errors"
	"strings"
	"testing"

	"kpi-sql-ai/backend/internal/guard"
	"kpi-sql-ai/backend/internal/planner"
	"kpi-sql-ai/backend/internal/renderer"
)

// Varian tabel (2026-08-04): hourly & bh_activeuser, ortogonal terhadap
// teknologi. Yang dijaga di file ini adalah hal-hal yang baru bisa rusak
// SETELAH satu teknologi punya lebih dari satu tabel.

func intentVarian(metric, variant, grain string) planner.QueryIntent {
	return planner.QueryIntent{
		Metrics:      []string{metric},
		Dimensions:   []string{"site"},
		TableVariant: variant,
		TimeGrain:    grain,
		DateFrom:     "2026-06-01",
		DateTo:       "2026-06-02",
	}
}

// TestVarianMemilihTabelFisik — metric tetap menunjuk tabel daily lewat
// `table:`, jadi satu-satunya yang boleh memindahkan query ke tabel lain adalah
// TableVariant. Kalau resolusinya putus, query diam-diam jalan di tabel daily
// dan user menerima angka harian untuk pertanyaan per jam.
func TestVarianMemilihTabelFisik(t *testing.T) {
	cat := loadCatalog(t)

	kasus := []struct {
		nama     string
		metric   string
		variant  string
		grain    string
		mauTabel string
		mauKolom string
	}{
		{"4G daily (default)", "rrc_setup_sr", "", "day", "public.meas_4g_daily", "m.date"},
		{"4G daily eksplisit", "rrc_setup_sr", "daily", "day", "public.meas_4g_daily", "m.date"},
		{"4G hourly", "rrc_setup_sr", "hourly", "hour", "public.meas_4g_hourly", "m.datetime"},
		{"2G hourly", "tch_availability_2g", "hourly", "hour", "public.meas_2g_hourly", "m.datetime"},
		{"5G hourly", "nr_mobility_5g", "hourly", "hour", "public.meas_5g_hourly", "m.datetime"},
		{"4G busy hour", "rrc_setup_sr", "bh_activeuser", "day", "public.meas_4g_daily_bh_activeuser", "m.date"},
		{"5G busy hour", "nr_mobility_5g", "bh_activeuser", "day", "public.meas_5g_daily_bh_activeuser", "m.date"},
	}

	for _, k := range kasus {
		t.Run(k.nama, func(t *testing.T) {
			sql, _, _, _, err := renderer.Render(intentVarian(k.metric, k.variant, k.grain), cat)
			if err != nil {
				t.Fatalf("render: %v", err)
			}
			if !strings.Contains(sql, k.mauTabel) {
				t.Errorf("SQL tidak menyentuh %s:\n%s", k.mauTabel, sql)
			}
			if !strings.Contains(sql, k.mauKolom) {
				t.Errorf("SQL tidak memakai kolom waktu %s:\n%s", k.mauKolom, sql)
			}
		})
	}
}

// TestBusyHour2GDitolak — 2G TIDAK punya tabel _bh_activeuser. Yang ada
// meas_2g_daily_bh_traffic, dan basisnya beda (Erlang traffic, bukan active
// user) sehingga angkanya tidak sebanding dengan 4G/5G.
//
// Kegagalan yang dijaga di sini BUKAN "error-nya hilang" tapi "diam-diam jatuh
// ke meas_2g_daily": query tetap jalan, angkanya kelihatan wajar, dan tidak ada
// yang memberi tahu user bahwa yang dijawab bukan yang ditanya.
func TestBusyHour2GDitolak(t *testing.T) {
	cat := loadCatalog(t)

	_, _, _, _, err := renderer.Render(intentVarian("tch_availability_2g", "bh_activeuser", "day"), cat)
	if err == nil {
		t.Fatal("busy hour 2G dirender tanpa error — seharusnya ditolak")
	}
	if !errors.Is(err, renderer.ErrVariantTidakTersedia) {
		t.Fatalf("error harus ErrVariantTidakTersedia supaya bisa jadi clarification_needed, dapat: %v", err)
	}
}

// TestGrainHourTidakDiCastKeDate — `::date` pada grain hour membuang jamnya,
// dan itu satu-satunya hal yang membedakannya dari grain day. Kalau cast itu
// ikut, seluruh 24 jam runtuh jadi satu baris per hari tanpa error apa pun.
func TestGrainHourTidakDiCastKeDate(t *testing.T) {
	cat := loadCatalog(t)

	sql, _, _, _, err := renderer.Render(intentVarian("rrc_setup_sr", "hourly", "hour"), cat)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if !strings.Contains(sql, "date_trunc('hour', m.datetime)") {
		t.Errorf("grain hour tidak memakai date_trunc('hour', ...):\n%s", sql)
	}
	if strings.Contains(sql, "date_trunc('hour', m.datetime)::date") {
		t.Errorf("grain hour di-cast ke ::date — jamnya hilang:\n%s", sql)
	}
}

// TestGrainDayDiTabelHourlyDiTruncate — tabel hourly berkolom timestamp, jadi
// grain day TIDAK boleh mengembalikan kolomnya apa adanya. Kalau itu terjadi,
// user meminta data harian dan menerima 24 baris per hari yang semuanya diberi
// label tanggal yang sama.
func TestGrainDayDiTabelHourlyDiTruncate(t *testing.T) {
	cat := loadCatalog(t)

	sql, _, _, _, err := renderer.Render(intentVarian("rrc_setup_sr", "hourly", "day"), cat)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if !strings.Contains(sql, "date_trunc('day', m.datetime)::date") {
		t.Errorf("grain day di tabel hourly tidak di-truncate:\n%s", sql)
	}
}

// TestBatasAtasTimestampInklusif — INI bug yang paling berbahaya di seluruh
// fitur varian, karena tidak memunculkan error sama sekali.
//
// `m.datetime between $1 and $2` dengan $2 = '2026-06-02' ditafsirkan Postgres
// sebagai 2026-06-02 00:00:00, jadi SELURUH hari terakhir hilang dari hasil.
// Angkanya cuma diam-diam kurang sehari.
//
// Batas atas dibuat eksklusif di awal hari berikutnya, bukan 23:59:59 —
// pendekatan itu masih membuang baris di detik terakhir dan pecah kalau
// kolomnya punya presisi sub-detik.
func TestBatasAtasTimestampInklusif(t *testing.T) {
	cat := loadCatalog(t)

	sql, _, _, _, err := renderer.Render(intentVarian("rrc_setup_sr", "hourly", "hour"), cat)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if strings.Contains(sql, "m.datetime between") {
		t.Errorf("kolom timestamp masih memakai BETWEEN — hari terakhir akan hilang:\n%s", sql)
	}
	if !strings.Contains(sql, "$2::date + interval '1 day'") {
		t.Errorf("batas atas timestamp tidak eksklusif di hari berikutnya:\n%s", sql)
	}
}

// TestJalurDailyTidakBerubah — varian tidak boleh mengubah SQL yang sudah
// diverifikasi sel-per-sel dengan query tulisan tangan client (gate M2).
func TestJalurDailyTidakBerubah(t *testing.T) {
	cat := loadCatalog(t)

	sql, _, _, _, err := renderer.Render(intentVarian("rrc_setup_sr", "", "day"), cat)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if !strings.Contains(sql, "m.date between $1 and $2") {
		t.Errorf("jalur daily tidak lagi memakai `between $1 and $2`:\n%s", sql)
	}
	if strings.Contains(sql, "interval '1 day'") {
		t.Errorf("jalur daily ikut terkena perlakuan timestamp:\n%s", sql)
	}
}

// TestUnionIkutVarian — query lintas teknologi harus memakai varian yang sama
// di SEMUA cabang. Mencampur hourly dengan daily menghasilkan kolom `period`
// yang artinya berbeda per baris.
func TestUnionIkutVarian(t *testing.T) {
	cat := loadCatalog(t)

	intent := planner.QueryIntent{
		Metrics:      []string{"payload_mbyte", "payload_mbyte_2g"},
		Dimensions:   []string{"site"},
		TableVariant: "hourly",
		TimeGrain:    "hour",
		DateFrom:     "2026-06-01",
		DateTo:       "2026-06-02",
	}
	sql, _, _, _, err := renderer.Render(intent, cat)
	if err != nil {
		t.Fatalf("render union: %v", err)
	}
	for _, mau := range []string{"public.meas_2g_hourly", "public.meas_4g_hourly"} {
		if !strings.Contains(sql, mau) {
			t.Errorf("cabang %s tidak ada di union:\n%s", mau, sql)
		}
	}
	for _, jangan := range []string{"public.meas_2g_daily", "public.meas_4g_daily"} {
		if strings.Contains(sql, jangan) {
			t.Errorf("cabang %s ikut padahal varian hourly — campuran varian:\n%s", jangan, sql)
		}
	}
	// Kolom family tetap terisi. Kalau kunci grid tertukar ke tabel fisik,
	// setiap family jadi `cast(null as numeric)` tanpa error apa pun.
	if strings.Contains(sql, "cast(null as numeric) as payload") {
		t.Errorf("family payload jadi NULL di union hourly — kunci grid kemungkinan memakai tabel fisik:\n%s", sql)
	}
}

// TestUnionJatuhkanTechTanpaVarian — teknologi yang tidak punya tabel untuk
// varian yang diminta DIJATUHKAN dari union, bukan menggagalkan seluruh query.
//
// Keputusan user 2026-08-04 setelah melihatnya di UI: "payload, availability
// 2g 4g 5g di busy hour" sebelumnya tidak menghasilkan apa pun, padahal dua
// dari tiga teknologi bisa dijawab.
//
// Peringatannya WAJIB ada. Hasil yang kehilangan satu teknologi tanpa
// pemberitahuan terlihat persis seperti hasil yang lengkap — dan di sini
// bedanya bukan kolom kosong, melainkan BARIS yang tidak pernah muncul.
func TestUnionJatuhkanTechTanpaVarian(t *testing.T) {
	cat := loadCatalog(t)

	intent := planner.QueryIntent{
		Metrics:      []string{"payload_mbyte_2g", "payload_mbyte", "payload_mbyte_5g"},
		Dimensions:   []string{"site"},
		TableVariant: "bh_activeuser",
		TimeGrain:    "day",
		DateFrom:     "2026-06-01",
		DateTo:       "2026-06-02",
	}
	sql, _, _, warnings, err := renderer.Render(intent, cat)
	if err != nil {
		t.Fatalf("render seharusnya berhasil dengan 4G+5G, malah gagal: %v", err)
	}
	for _, mau := range []string{"meas_4g_daily_bh_activeuser", "meas_5g_daily_bh_activeuser"} {
		if !strings.Contains(sql, mau) {
			t.Errorf("cabang %s tidak ada:\n%s", mau, sql)
		}
	}
	if strings.Contains(sql, "meas_2g") {
		t.Errorf("cabang 2G ikut padahal tidak punya tabel busy hour:\n%s", sql)
	}

	var adaPeringatan bool
	for _, w := range warnings {
		if strings.Contains(w, "2G") {
			adaPeringatan = true
		}
	}
	if !adaPeringatan {
		t.Errorf("2G dijatuhkan tanpa peringatan — user tidak punya cara tahu barisnya hilang. warnings=%v", warnings)
	}
}

// TestUnionSemuaTechTanpaVarian — kalau TIDAK ADA teknologi yang punya varian
// itu, barulah query gagal. Mengembalikan union kosong akan terlihat seperti
// "tidak ada data", padahal artinya "pertanyaan ini tidak bisa dijawab".
func TestUnionSemuaTechTanpaVarian(t *testing.T) {
	cat := loadCatalog(t)

	intent := planner.QueryIntent{
		Metrics:      []string{"payload_mbyte_2g", "tch_availability_2g"},
		Dimensions:   []string{"site"},
		TableVariant: "bh_activeuser",
		TimeGrain:    "day",
		DateFrom:     "2026-06-01",
		DateTo:       "2026-06-02",
	}
	_, _, _, _, err := renderer.Render(intent, cat)
	if err == nil {
		t.Fatal("semua teknologi tanpa varian seharusnya gagal, bukan menghasilkan hasil kosong")
	}
	if !errors.Is(err, renderer.ErrVariantTidakTersedia) {
		t.Fatalf("error harus ErrVariantTidakTersedia, dapat: %v", err)
	}
}

// TestGuardPakaiBatasVarianSendiri — batas rentang HARUS diambil dari varian
// yang benar-benar dirender.
//
// Dulu guard mengambil batas paling longgar di seluruh tabel. Itu benar selama
// semua tabel daily; sejak hourly masuk, query hourly pada grain day mewarisi
// jatah 92 hari milik tabel daily padahal tabelnya membatasi 7. Diukur
// 2026-08-04: ~4,8 detik per hari, jadi 92 hari ≈ 7 menit menembak DB produksi.
func TestGuardPakaiBatasVarianSendiri(t *testing.T) {
	cat := loadCatalog(t)

	// 30 hari: sah untuk daily (92), jauh di atas batas hourly (7).
	if err := guard.ValidateDateRange("2026-06-01", "2026-07-01", "day", "", cat); err != nil {
		t.Errorf("30 hari grain day varian daily seharusnya lolos: %v", err)
	}
	if err := guard.ValidateDateRange("2026-06-01", "2026-07-01", "day", "hourly", cat); err == nil {
		t.Error("30 hari grain day varian hourly seharusnya ditolak (batas 7 hari)")
	}

	// Grain hour dibatasi 2 hari.
	if err := guard.ValidateDateRange("2026-06-01", "2026-06-02", "hour", "hourly", cat); err != nil {
		t.Errorf("1 hari grain hour seharusnya lolos: %v", err)
	}
	if err := guard.ValidateDateRange("2026-06-01", "2026-06-10", "hour", "hourly", cat); err == nil {
		t.Error("9 hari grain hour seharusnya ditolak (batas 2 hari)")
	}
}
