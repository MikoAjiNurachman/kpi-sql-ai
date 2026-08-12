package api

import (
	"strings"
	"testing"

	"kpi-sql-ai/backend/internal/catalog"
	"kpi-sql-ai/backend/internal/planner"
)

// TestBusyHour2GJadiKlarifikasi — kombinasi (2G, busy hour) memang tidak punya
// tabel, dan itu bukan kegagalan teknis melainkan pertanyaan yang tidak bisa
// dijawab.
//
// Dua hal yang dijaga di sini, dan yang KEDUA yang gampang hilang saat refactor:
//
//  1. Hasilnya klarifikasi, bukan error 500.
//  2. Kalimatnya untuk USER. Pesan mentah renderer menyebut "meas_2g_daily" —
//     nama tabel internal yang tidak berarti apa-apa bagi orang yang bertanya
//     soal busy hour, dan membocorkan skema client ke antarmuka.
func TestBusyHour2GJadiKlarifikasi(t *testing.T) {
	cat, err := catalog.Load("../../catalog")
	if err != nil {
		t.Fatalf("load catalog: %v", err)
	}

	intent := &planner.QueryIntent{
		Metrics:      []string{"tch_availability_2g"},
		Dimensions:   []string{"site"},
		TableVariant: "bh_activeuser",
		TimeGrain:    "day",
		DateFrom:     "2026-06-01",
		DateTo:       "2026-06-02",
	}

	out := finalizeAsk("tch availability busy hour per site Juni 2026", intent, cat)

	if out.Clarification == "" {
		t.Fatalf("busy hour 2G tidak menghasilkan klarifikasi (sql=%q errcode=%q)", out.SQL, out.ErrCode)
	}
	if out.SQL != "" {
		t.Errorf("SQL tetap dirender padahal varian tidak tersedia: %s", out.SQL)
	}
	if strings.Contains(out.Clarification, "meas_") {
		t.Errorf("klarifikasi membocorkan nama tabel internal: %q", out.Clarification)
	}
	// Harus menawarkan jalan keluar. User yang cuma diberi tahu "tidak
	// tersedia" akan menebak ulang pertanyaannya, dan tebakan berikutnya
	// biasanya lebih buruk.
	if !strings.Contains(strings.ToLower(out.Clarification), "4g") {
		t.Errorf("klarifikasi tidak menyebut alternatif yang tersedia: %q", out.Clarification)
	}
}

// TestVarianDailyTetapJalan — penjagaan sisi lain: gate di atas tidak boleh
// ikut menangkap kombinasi yang sah.
func TestVarianDailyTetapJalan(t *testing.T) {
	cat, err := catalog.Load("../../catalog")
	if err != nil {
		t.Fatalf("load catalog: %v", err)
	}

	for _, k := range []struct {
		nama    string
		variant string
		grain   string
		metric  string
	}{
		{"2G daily", "", "day", "tch_availability_2g"},
		{"2G hourly", "hourly", "hour", "tch_availability_2g"},
		{"4G busy hour", "bh_activeuser", "day", "rrc_setup_sr"},
	} {
		t.Run(k.nama, func(t *testing.T) {
			intent := &planner.QueryIntent{
				Metrics:      []string{k.metric},
				Dimensions:   []string{"site"},
				TableVariant: k.variant,
				TimeGrain:    k.grain,
				DateFrom:     "2026-06-01",
				DateTo:       "2026-06-02",
			}
			out := finalizeAsk("tanya", intent, cat)
			if out.SQL == "" {
				t.Errorf("kombinasi sah malah tidak menghasilkan SQL (clarification=%q errcode=%q)",
					out.Clarification, out.ErrCode)
			}
		})
	}
}
