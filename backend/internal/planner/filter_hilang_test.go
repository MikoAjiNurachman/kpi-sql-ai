package planner_test

import (
	"strings"
	"testing"

	"kpi-sql-ai/backend/internal/planner"
)

// TestDetectFilterHilang — filter yang hilang TIDAK menghasilkan error. Query
// tetap jalan dan mengembalikan SELURUH jaringan dengan angka yang terlihat
// wajar, jadi satu-satunya pertahanan adalah membuatnya terlihat.
//
// Terlihat langsung di uji UI 2026-08-04: "…filter site id UPD012, UPD001…"
// menghasilkan SQL tanpa filter apa pun. Terkunci juga sebagai gold g032.
func TestDetectFilterHilang(t *testing.T) {
	kasus := []struct {
		nama          string
		question      string
		intent        planner.QueryIntent
		mauPeringatan bool
		mauSebut      string
	}{
		{
			nama:          "kode site disebut, filter kosong",
			question:      "payload per jam hari ini filter site id UPD012, UPD001 grouping per cell name",
			intent:        planner.QueryIntent{Metrics: []string{"payload_mbyte"}},
			mauPeringatan: true,
			mauSebut:      "UPD012",
		},
		{
			nama:     "kode site disebut, filter terpasang",
			question: "payload per jam hari ini filter site id UPD012, UPD001",
			intent: planner.QueryIntent{
				Metrics: []string{"payload_mbyte"},
				Filters: []planner.Filter{
					{Field: "site_id", Operator: "in", Values: []string{"UPD012", "UPD001"}},
				},
			},
			mauPeringatan: false,
		},
		{
			nama:     "sebagian terpasang",
			question: "payload untuk site AMB002 dan AMB003",
			intent: planner.QueryIntent{
				Metrics: []string{"payload_mbyte"},
				Filters: []planner.Filter{
					{Field: "site_id", Operator: "in", Values: []string{"AMB002"}},
				},
			},
			mauPeringatan: true,
			mauSebut:      "AMB003",
		},
		{
			// Peringatan yang sering salah akan diabaikan, dan setelah itu
			// peringatan yang benar ikut tidak terbaca. Empat kasus di bawah
			// menjaga polanya tetap sempit.
			nama:          "region PUMA bukan kode entitas",
			question:      "cssr per site di region PUMA Desember 2023",
			intent:        planner.QueryIntent{Metrics: []string{"cssr"}},
			mauPeringatan: false,
		},
		{
			nama:          "singkatan teknologi bukan kode entitas",
			question:      "payload 2g 4g 5g per site",
			intent:        planner.QueryIntent{Metrics: []string{"payload_mbyte"}},
			mauPeringatan: false,
		},
		{
			nama:          "nama KPI kapital bukan kode entitas",
			question:      "CSSR dan RRC per site Desember 2023",
			intent:        planner.QueryIntent{Metrics: []string{"cssr"}},
			mauPeringatan: false,
		},
		{
			nama:          "pertanyaan biasa tanpa kode",
			question:      "payload per site minggu lalu",
			intent:        planner.QueryIntent{Metrics: []string{"payload_mbyte"}},
			mauPeringatan: false,
		},
	}

	for _, k := range kasus {
		t.Run(k.nama, func(t *testing.T) {
			w := planner.DetectFilterHilang(k.question, k.intent)
			if k.mauPeringatan && w == "" {
				t.Fatal("tidak ada peringatan — filter hilang akan lolos tanpa terlihat")
			}
			if !k.mauPeringatan && w != "" {
				t.Fatalf("peringatan palsu: %q", w)
			}
			if k.mauSebut != "" && !strings.Contains(w, k.mauSebut) {
				t.Errorf("peringatan tidak menyebut %q: %q", k.mauSebut, w)
			}
		})
	}
}
