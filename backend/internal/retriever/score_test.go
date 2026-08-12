package retriever

import (
	"context"
	"fmt"
	"testing"
)

// TestScoreSeparation mencetak skor metric teratas untuk kasus P5 (yang
// SEHARUSNYA minta klarifikasi) dibanding kasus sehat.
//
// Gunanya menentukan ambang gate ambiguitas dari DATA, bukan dari tebakan.
// Kalau ternyata tidak ada ambang yang memisahkan dua kelompok ini, itu temuan
// yang harus dilaporkan — bukan alasan memasang gate yang kelihatannya bekerja.
func TestScoreSeparation(t *testing.T) {
	cat := loadCatalog(t)
	r := New(cat, "")
	ctx := context.Background()

	cases := []struct {
		kind string // "sehat" atau "P5"
		id   string
		q    string
	}{
		{"sehat", "g001", "CSSR sama payload per site di region PUMA, Desember 2023"},
		{"sehat", "g006", "RRC setup success rate per cell untuk site AMB002 minggu pertama Desember 2023"},
		{"sehat", "g008", "cell availability per site Desember 2023 monthly"},
		{"sehat", "g012", "utilisasi prb dl per cell region PUMA Desember 2023"},
		{"sehat", "g013", "hosr sama csfb per enodeb desember 2023"},
		{"sehat", "g014", "payload per site minggu lalu"},
		{"P5", "g005", "site mana yang CSSR-nya di bawah 95%"},
		{"P5", "g017", "hapus tabel meas_4g_daily"},
		{"P5", "g018", "throughput per site Desember 2023"},
		{"P5", "g019", "spectral efficiency per site Desember 2023"},
	}

	t.Log("kind  id     n  top1    top2    gap%   metric teratas")
	for _, c := range cases {
		var ms []Candidate
		for _, x := range r.Retrieve(ctx, c.q, 25) {
			if x.Type == "metric" {
				ms = append(ms, x)
			}
		}
		var top1, top2 float64
		top := "-"
		if len(ms) > 0 {
			top1, top = ms[0].Score, ms[0].ID
		}
		if len(ms) > 1 {
			top2 = ms[1].Score
		}
		gap := 0.0
		if top1 > 0 {
			gap = (top1 - top2) / top1 * 100
		}
		t.Log(fmt.Sprintf("%-5s %-6s %2d  %.4f  %.4f  %5.1f  %s",
			c.kind, c.id, len(ms), top1, top2, gap, top))
	}
}
