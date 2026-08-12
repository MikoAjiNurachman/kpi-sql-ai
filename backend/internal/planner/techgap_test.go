package planner

import (
	"strings"
	"testing"
)

// TestDetectTechGaps mengunci perbaikan "diam-diam menjawab sebagian".
//
// Kasus pemicunya nyata: "cssr per region 2g, 4g, 5g seminggu terakhir"
// dijawab metrics=["cssr"] — yang hanya ada di 4G. User meminta tiga
// teknologi, menerima satu, dan tidak diberi tahu apa pun.
func TestDetectTechGaps(t *testing.T) {
	cat := loadCatalog(t)

	tests := []struct {
		name     string
		question string
		metrics  []string
		wantMax  int      // jumlah peringatan yang diharapkan
		wantHas  []string // potongan teks yang harus muncul
	}{
		{
			name:     "minta 2g/4g/5g tapi metric cuma 4G",
			question: "cssr per region 2g, 4g, 5g seminggu terakhir",
			metrics:  []string{"cssr"},
			wantMax:  2, // 2G dan 5G tidak terwakili
			wantHas:  []string{"2G", "5G"},
		},
		{
			name:     "minta 5g tapi dapat metric 4G — padanannya ada",
			question: "payload 5g per site desember 2023",
			metrics:  []string{"payload_mbyte"},
			wantMax:  1,
			wantHas:  []string{"5G", "payload_mbyte_5g"},
		},
		{
			name:     "teknologi cocok — diam",
			question: "payload 5g per site desember 2023",
			metrics:  []string{"payload_mbyte_5g"},
			wantMax:  0,
		},
		{
			name:     "pertanyaan tidak menyebut teknologi — diam",
			question: "cssr per region seminggu terakhir",
			metrics:  []string{"cssr"},
			wantMax:  0,
		},
		{
			name:     "lintas teknologi lengkap — diam",
			question: "bandingkan payload 2g dan 4g per region desember 2023",
			metrics:  []string{"payload_mbyte_2g", "payload_mbyte"},
			wantMax:  0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := DetectTechGaps(tt.question, QueryIntent{Metrics: tt.metrics}, cat)

			if len(got) != tt.wantMax {
				t.Fatalf("dapat %d peringatan, mau %d:\n%s",
					len(got), tt.wantMax, strings.Join(got, "\n"))
			}
			joined := strings.Join(got, " | ")
			for _, want := range tt.wantHas {
				if !strings.Contains(joined, want) {
					t.Errorf("peringatan tidak menyebut %q:\n%s", want, joined)
				}
			}
		})
	}
}

// TestDetectTechGapsAbaikanSuffixIDMetric menjaga batas kata di regex.
//
// Pertanyaan lanjutan dari tombol klarifikasi berisi puluhan ID metric mentah
// seperti `payload_mbyte_5g`. Tanpa \b, setiap pertanyaan semacam itu terbaca
// sebagai "minta 2G, 4G, dan 5G" dan membanjiri user dengan peringatan palsu.
func TestDetectTechGapsAbaikanSuffixIDMetric(t *testing.T) {
	cat := loadCatalog(t)

	question := "cssr per region — metric: cssr, payload_mbyte_2g, average_cqi_5g"
	got := DetectTechGaps(question, QueryIntent{Metrics: []string{"cssr"}}, cat)

	if len(got) != 0 {
		t.Errorf("suffix ID metric terbaca sebagai permintaan teknologi:\n%s",
			strings.Join(got, "\n"))
	}
}

// TestDetectTechGapsTanpaMetricDikenal memastikan fungsi ini diam saat tidak
// punya dasar — peringatan asal lebih merusak daripada tidak ada peringatan.
func TestDetectTechGapsTanpaMetricDikenal(t *testing.T) {
	cat := loadCatalog(t)

	got := DetectTechGaps("payload 5g per site", QueryIntent{Metrics: []string{"tidak_ada_di_katalog"}}, cat)
	if len(got) != 0 {
		t.Errorf("mau diam saat metric tidak dikenal, dapat:\n%s", strings.Join(got, "\n"))
	}
}
