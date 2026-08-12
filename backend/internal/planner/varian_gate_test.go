package planner_test

import (
	"strings"
	"testing"

	"kpi-sql-ai/backend/internal/catalog"
	"kpi-sql-ai/backend/internal/planner"
)

func katalogProduksi(t *testing.T) *catalog.Catalog {
	t.Helper()
	cat, err := catalog.Load("../../catalog")
	if err != nil {
		t.Fatalf("load catalog: %v", err)
	}
	return cat
}

// TestDetectVarianTidakTersedia menjaga gate P5 untuk kombinasi (teknologi,
// varian) yang memang tidak punya tabel.
//
// Gate ini ada di PLANNER, bukan cuma di renderer, dan itu disengaja: renderer
// juga menolaknya, tapi cmd/evalrun menilai INTENT dan tidak pernah merender.
// Terukur 2026-08-04 lewat gold g029 — /ask menolak dengan benar sementara eval
// melaporkannya sebagai sukses. Gate yang tidak bisa diukur adalah gate yang
// diam-diam bisa hilang.
func TestDetectVarianTidakTersedia(t *testing.T) {
	cat := katalogProduksi(t)

	kasus := []struct {
		nama     string
		question string
		intent   planner.QueryIntent
		mauPesan bool
	}{
		{
			// Jalan masuk #1: model MENGISI varian yang tidak ada.
			nama:     "2G + bh eksplisit",
			question: "tch availability busy hour per site Juni 2026",
			intent: planner.QueryIntent{
				Metrics: []string{"tch_availability_2g"}, TableVariant: "bh_activeuser",
			},
			mauPesan: true,
		},
		{
			// Jalan masuk #2: model TIDAK mengisi varian padahal diminta.
			// Tanpa penanganan ini intent-nya terlihat sah dan dirender dari
			// tabel daily, tanpa satu pun tanda busy hour-nya diabaikan.
			nama:     "2G + bh tersirat dari pertanyaan",
			question: "tch availability busy hour per site Juni 2026",
			intent: planner.QueryIntent{
				Metrics: []string{"tch_availability_2g"},
			},
			mauPesan: true,
		},
		{
			nama:     "2G + jam sibuk (bahasa Indonesia)",
			question: "tch availability jam sibuk per site Juni 2026",
			intent: planner.QueryIntent{
				Metrics: []string{"tch_availability_2g"},
			},
			mauPesan: true,
		},
		{
			nama:     "4G busy hour — tabelnya ADA",
			question: "cssr busy hour per site Desember 2023",
			intent: planner.QueryIntent{
				Metrics: []string{"cssr"}, TableVariant: "bh_activeuser",
			},
			mauPesan: false,
		},
		{
			nama:     "5G busy hour — tabelnya ADA",
			question: "nr mobility busy hour per site Juni 2026",
			intent: planner.QueryIntent{
				Metrics: []string{"nr_mobility_5g"}, TableVariant: "bh_activeuser",
			},
			mauPesan: false,
		},
		{
			nama:     "2G hourly — tabelnya ADA",
			question: "tch availability per jam per site",
			intent: planner.QueryIntent{
				Metrics: []string{"tch_availability_2g"}, TableVariant: "hourly",
			},
			mauPesan: false,
		},
		{
			// SEBAGIAN teknologi punya varian ini -> JANGAN gagalkan seluruh
			// pertanyaan. Cabang 2G dijatuhkan renderer beserta peringatan;
			// 4G dan 5G tetap dijawab.
			//
			// Ini merevisi perilaku awal yang menolak seluruh query. Keputusan
			// user 2026-08-04 setelah melihatnya di UI: pertanyaan "payload,
			// availability 2g 4g 5g di busy hour" jadi tidak menghasilkan apa
			// pun, padahal dua dari tiga teknologinya bisa dijawab.
			nama:     "campuran 2G+4G busy hour",
			question: "payload 2g dan 4g busy hour per site Juni 2026",
			intent: planner.QueryIntent{
				Metrics:      []string{"payload_mbyte_2g", "payload_mbyte"},
				TableVariant: "bh_activeuser",
			},
			mauPesan: false,
		},
		{
			nama:     "campuran 2G+5G busy hour",
			question: "payload 2g dan 5g busy hour per site Juni 2026",
			intent: planner.QueryIntent{
				Metrics:      []string{"payload_mbyte_2g", "payload_mbyte_5g"},
				TableVariant: "bh_activeuser",
			},
			mauPesan: false,
		},
		{
			// Kontrol negatif: pertanyaan biasa tidak boleh tersangkut.
			nama:     "2G harian biasa",
			question: "tch availability per site Juni 2026",
			intent: planner.QueryIntent{
				Metrics: []string{"tch_availability_2g"},
			},
			mauPesan: false,
		},
		{
			// "bh" sendirian TIDAK diperlakukan sebagai busy hour — terlalu
			// sering muncul sebagai bagian kata lain.
			nama:     "kata lain yang memuat bh",
			question: "tch availability per site di subnetwork BHR01",
			intent: planner.QueryIntent{
				Metrics: []string{"tch_availability_2g"},
			},
			mauPesan: false,
		},
	}

	for _, k := range kasus {
		t.Run(k.nama, func(t *testing.T) {
			pesan := planner.DetectVarianTidakTersedia(k.question, k.intent, cat)
			if k.mauPesan && pesan == "" {
				t.Fatal("gate tidak menyala — kombinasi ini akan dijawab dari tabel yang salah tanpa peringatan")
			}
			if !k.mauPesan && pesan != "" {
				t.Fatalf("gate menyala untuk kombinasi yang sah: %q", pesan)
			}
			if !k.mauPesan {
				return
			}
			// Pesannya untuk USER: tidak boleh membocorkan nama tabel internal,
			// dan harus menawarkan jalan keluar.
			if strings.Contains(pesan, "meas_") {
				t.Errorf("pesan membocorkan nama tabel internal: %q", pesan)
			}
			if !strings.Contains(strings.ToLower(pesan), "4g") {
				t.Errorf("pesan tidak menyebut alternatif yang tersedia: %q", pesan)
			}
		})
	}
}
