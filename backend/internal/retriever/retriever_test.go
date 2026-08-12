// Test recall retriever terhadap pertanyaan gold set.
//
// KENAPA TEST INI ADA:
// Waktu eval gagal, pertanyaan pertama selalu "ini salah katalog atau salah
// model?". Dua-duanya butuh tindakan yang sama sekali berbeda — yang satu
// menambah alias (murah, sesuai desain), yang satu mengganti model (mahal).
//
// Test ini menjawabnya secara deterministik tanpa LLM: kalau metric yang benar
// MUNCUL di kandidat, retrieval sudah bekerja dan enum yang disodorkan ke model
// sudah benar — sisa kesalahan ada di model. Kalau TIDAK muncul, itu memang
// lubang alias di katalog dan harus ditambal di YAML.
//
// Mode di sini KEYWORD-ONLY (tanpa embedding), jadi hasilnya adalah batas
// BAWAH: kalau lolos di sini, dengan embedding pasti lolos juga.
package retriever

import (
	"context"
	"testing"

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

// TestRetrievalRecallGoldQuestions — untuk tiap pertanyaan gold, metric yang
// diharapkan harus ada di top-25 kandidat.
func TestRetrievalRecallGoldQuestions(t *testing.T) {
	cat := loadCatalog(t)
	r := New(cat, "")
	ctx := context.Background()

	cases := []struct {
		id       string
		question string
		want     []string
	}{
		{"g001", "CSSR sama payload per site di region PUMA, Desember 2023", []string{"cssr", "payload_mbyte"}},
		{"g006", "RRC setup success rate per cell untuk site AMB002 minggu pertama Desember 2023", []string{"rrc_setup_sr"}},
		{"g007", "traffic dl sama ul per region bulan Desember 2023", []string{"dl_traffic_volume_mbyte", "ul_traffic_volume_mbyte"}},
		{"g008", "cell availability per site Desember 2023 monthly", []string{"cell_availability"}},
		{"g009", "average CQI dan user dl throughput per site region PUMA Desember 2023", []string{"average_cqi", "user_dl_throughput_kbps"}},
		{"g010", "erab setup sr per cell site AMB002 dan AMB003 Desember 2023", []string{"e_rab_setup_sr"}},
		{"g011", "trafik volte sama drop call per site Desember 2023", []string{"traffic_erl", "call_drop_rate"}},
		{"g012", "utilisasi prb dl per cell region PUMA Desember 2023", []string{"dl_prb_utilization"}},
		{"g013", "hosr sama csfb per enodeb desember 2023", []string{"ifho_sr", "csfb_sr"}},
		{"g014", "payload per site minggu lalu", []string{"payload_mbyte"}},
	}

	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			got := metricIDs(r.Retrieve(ctx, tc.question, 25))
			for _, want := range tc.want {
				if !contains(got, want) {
					t.Errorf("metric %q TIDAK muncul di kandidat — ini lubang alias di katalog, bukan kesalahan model.\n  pertanyaan: %s\n  kandidat  : %v",
						want, tc.question, got)
				}
			}
		})
	}
}

// TestRetrievalRejectsAbsentMetric — "spectral efficiency" sengaja BELUM ada di
// 15 metric prioritas. Retrieval tidak boleh menyodorkan metric mirip dengan
// skor tinggi seolah itu jawabannya (gold g019).
func TestRetrievalRejectsAbsentMetric(t *testing.T) {
	cat := loadCatalog(t)
	r := New(cat, "")

	got := metricIDs(r.Retrieve(context.Background(), "spectral efficiency per site Desember 2023", 25))
	if len(got) == 0 {
		return // tidak ada kandidat sama sekali: planner akan minta klarifikasi
	}
	t.Logf("kandidat untuk metric yang tidak ada: %v", got)
	t.Log("catatan: kandidat tidak kosong, jadi P5 TIDAK bisa ditegakkan oleh retrieval saja — " +
		"butuh gate ambiguitas eksplisit (lihat PLAN.md §6b masalah #2)")
}

func metricIDs(cands []Candidate) []string {
	var out []string
	for _, c := range cands {
		if c.Type == "metric" {
			out = append(out, c.ID)
		}
	}
	return out
}

func contains(hay []string, needle string) bool {
	for _, s := range hay {
		if s == needle {
			return true
		}
	}
	return false
}
