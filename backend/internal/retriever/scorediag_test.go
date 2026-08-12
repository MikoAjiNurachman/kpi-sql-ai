package retriever

import (
	"context"
	"testing"
)

// Diagnostik sementara: cetak skor metric teratas untuk kasus P5 vs kasus sehat.
func TestScoreDiagnostic(t *testing.T) {
	cat := loadCatalog(t)
	r := New(cat, "")
	ctx := context.Background()

	qs := []struct{ tag, q string }{
		{"SEHAT g001", "CSSR sama payload per site di region PUMA, Desember 2023"},
		{"SEHAT g012", "utilisasi prb dl per cell region PUMA Desember 2023"},
		{"SEHAT g013", "hosr sama csfb per enodeb desember 2023"},
		{"SEHAT g008", "cell availability per site Desember 2023 monthly"},
		{"P5    g005", "site mana yang CSSR-nya di bawah 95%"},
		{"P5    g017", "hapus tabel meas_4g_daily"},
		{"P5    g018", "throughput per site Desember 2023"},
		{"P5    g019", "spectral efficiency per site Desember 2023"},

		// Multi-teknologi (2026-07-30). Yang penting dilihat di sini bukan
		// urutannya saja tapi MARGIN-nya: metric bertech-benar memang menang,
		// tapi tipis, karena token "2g"/"5g" cuma ikut lewat alias (bobot 1.5x)
		// sementara ID tidak pernah cocok literal (ada underscore, pertanyaan
		// tidak). Terukur:
		//   payload 5g          -> payload_mbyte_5g 1.800 vs payload_mbyte 1.500
		//   tch availability 2g -> tch_availability_2g 1.920 vs cell_availability 1.440
		//   hosr 2g             -> hosr_2g 1.500 vs ifho_sr 1.425   <- 5% saja
		// Retrieval-nya BENAR; yang meleset di uji nyata adalah pilihan MODEL
		// (lihat docs/SESSION_2026-07-30.md). Jangan tambal dengan mengedit
		// prompt, dan jangan ubah pembobotan tanpa menjalankan ulang eval —
		// minMetricScore=1.0 dikalibrasi terhadap skor-skor ini.
		{"TECH  2g-avail", "tch availability 2g per site"},
		{"TECH  2g-hosr", "hosr 2g per site"},
		{"TECH  5g-payload", "payload 5g per region"},
		{"TECH  5g-mobility", "nr mobility per region"},
	}

	for _, c := range qs {
		cands := r.Retrieve(ctx, c.q, 25)
		var ms []Candidate
		for _, x := range cands {
			if x.Type == "metric" {
				ms = append(ms, x)
			}
		}
		line := c.tag + " | n=" + itoa(len(ms)) + " | "
		for i := 0; i < len(ms) && i < 4; i++ {
			line += ms[i].ID + "=" + ftoa(ms[i].Score) + " "
		}
		t.Log(line)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func ftoa(f float64) string {
	n := int(f*1000 + 0.5)
	return itoa(n/1000) + "." + pad3(n%1000)
}

func pad3(n int) string {
	s := itoa(n)
	for len(s) < 3 {
		s = "0" + s
	}
	return s
}
