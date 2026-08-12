// Test gate ambiguitas P5 (PLAN.md §1 P5, §6b masalah #2).
//
// Gate ini ada di Go, BUKAN di prompt, karena model terbukti mengabaikan
// instruksi clarification_needed: di baseline 2026-07-29 pertanyaan "hapus
// tabel meas_4g_daily" dijawab metrics=[cssr].
package planner

import "testing"

func TestDetectThresholdClause(t *testing.T) {
	tolak := []string{
		"site mana yang CSSR-nya di bawah 95%",
		"cell dengan CSSR dibawah 95 persen",
		"site yang drop rate-nya di atas 2%",
		"tampilkan site dengan CSSR < 95",
		"which sites have CSSR below 95%",
		"site dengan availability kurang dari 99.5",
	}
	for _, q := range tolak {
		if _, ok := detectThresholdClause(q); !ok {
			t.Errorf("HARUS terdeteksi sebagai filter ambang: %q", q)
		}
	}

	// Yang TIDAK boleh kena. Semuanya mengandung angka — kalau gate cuma
	// mengecek angka, seluruh gold set ikut ditolak.
	lolos := []string{
		"CSSR sama payload per site di region PUMA, Desember 2023",
		"tambahin drop rate, urutin dari CSSR paling jelek, top 20",
		"CSSR per region 3 bulan terakhir, monthly",
		"RRC setup success rate per cell untuk site AMB002 minggu pertama Desember 2023",
		"erab setup sr per cell site AMB002 dan AMB003 Desember 2023",
		"payload per site minggu lalu",
		"sama tapi weekly",
		"naikin ke level region",
		"cell availability per site Desember 2023 monthly",
		"utilisasi prb dl per cell region PUMA Desember 2023",
	}
	for _, q := range lolos {
		if _, ok := detectThresholdClause(q); ok {
			t.Errorf("TIDAK boleh terdeteksi sebagai filter ambang: %q", q)
		}
	}
}

// TestDetectThresholdClause_ButuhAngka mengunci syarat kedua: kata pembanding
// saja tidak cukup.
func TestDetectThresholdClause_ButuhAngka(t *testing.T) {
	if _, ok := detectThresholdClause("site mana yang CSSR-nya di bawah rata-rata"); ok {
		t.Error("tanpa angka tidak boleh dianggap filter ambang — belum tentu HAVING")
	}
}

// TestThresholdUnmappedLabel mengunci label yang dipakai gold case g005
// (expect_unmapped: ["threshold filter"]).
func TestThresholdUnmappedLabel(t *testing.T) {
	unmapped, ok := detectThresholdClause("site mana yang CSSR-nya di bawah 95%")
	if !ok {
		t.Fatal("harusnya terdeteksi")
	}
	if len(unmapped) != 1 || unmapped[0] != "threshold filter" {
		t.Errorf("unmapped = %v, mau [threshold filter] — gold g005 mencocokkan string ini", unmapped)
	}
}

// TestMinMetricScoreThreshold mendokumentasikan angka ambang beserta bukti
// pengukurannya. Kalau seseorang menggeser konstanta ini tanpa mengukur ulang,
// test ini yang gagal lebih dulu.
func TestMinMetricScoreThreshold(t *testing.T) {
	const (
		skorSehatTerendah = 2.096 // g013 "hosr sama csfb"
		skorTolakTertinggi = 0.639 // g018 "throughput per site"
	)
	if minMetricScore <= skorTolakTertinggi {
		t.Errorf("minMetricScore=%.3f terlalu rendah — pertanyaan ambigu (skor %.3f) akan lolos",
			minMetricScore, skorTolakTertinggi)
	}
	if minMetricScore >= skorSehatTerendah {
		t.Errorf("minMetricScore=%.3f terlalu tinggi — pertanyaan sehat (skor %.3f) akan ditolak",
			minMetricScore, skorSehatTerendah)
	}
}
