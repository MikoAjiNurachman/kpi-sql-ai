package planner

import (
	"encoding/json"
	"reflect"
	"testing"
)

// TestDedupeFilters mengunci perbaikan filter kembar.
//
// Kasus "dua filter identik" bukan hipotetis: qwen3.6-35b-a3b mengeluarkannya
// untuk "CSSR sama payload per site di region PUMA, Desember 2023" — dua kali
// {region, eq, [puma]} dalam satu intent, yang lolos sampai jadi
// `... AND region = $3 AND region = $4` di SQL yang dibaca client.
func TestDedupeFilters(t *testing.T) {
	tests := []struct {
		name string
		in   []Filter
		want []Filter
	}{
		{
			name: "duplikat persis dibuang",
			in: []Filter{
				{Field: "region", Operator: "eq", Values: []string{"puma"}},
				{Field: "region", Operator: "eq", Values: []string{"puma"}},
			},
			want: []Filter{
				{Field: "region", Operator: "eq", Values: []string{"puma"}},
			},
		},
		{
			name: "urutan nilai berbeda tetap dianggap sama",
			in: []Filter{
				{Field: "region", Operator: "in", Values: []string{"puma", "jakarta"}},
				{Field: "region", Operator: "in", Values: []string{"jakarta", "puma"}},
			},
			want: []Filter{
				{Field: "region", Operator: "in", Values: []string{"puma", "jakarta"}},
			},
		},
		{
			name: "field sama tapi nilai beda TIDAK digabung",
			in: []Filter{
				{Field: "region", Operator: "eq", Values: []string{"puma"}},
				{Field: "region", Operator: "eq", Values: []string{"jakarta"}},
			},
			want: []Filter{
				{Field: "region", Operator: "eq", Values: []string{"puma"}},
				{Field: "region", Operator: "eq", Values: []string{"jakarta"}},
			},
		},
		{
			name: "operator beda TIDAK digabung",
			in: []Filter{
				{Field: "region", Operator: "eq", Values: []string{"puma"}},
				{Field: "region", Operator: "not_in", Values: []string{"puma"}},
			},
			want: []Filter{
				{Field: "region", Operator: "eq", Values: []string{"puma"}},
				{Field: "region", Operator: "not_in", Values: []string{"puma"}},
			},
		},
		{
			name: "urutan yang tersisa dipertahankan",
			in: []Filter{
				{Field: "site", Operator: "eq", Values: []string{"AMB002"}},
				{Field: "region", Operator: "eq", Values: []string{"puma"}},
				{Field: "site", Operator: "eq", Values: []string{"AMB002"}},
			},
			want: []Filter{
				{Field: "site", Operator: "eq", Values: []string{"AMB002"}},
				{Field: "region", Operator: "eq", Values: []string{"puma"}},
			},
		},
		{
			name: "satu filter lewat apa adanya",
			in:   []Filter{{Field: "region", Operator: "eq", Values: []string{"puma"}}},
			want: []Filter{{Field: "region", Operator: "eq", Values: []string{"puma"}}},
		},
		{
			name: "kosong tetap kosong",
			in:   nil,
			want: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := DedupeFilters(tt.in)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("DedupeFilters()\n dapat: %+v\n  mau : %+v", got, tt.want)
			}
		})
	}
}

// TestNormalizeIntentMetricKembar mengunci perbaikan yang paling mahal
// dampaknya.
//
// ValidateIntent menolak metric kembar. Model rutin memproduksinya pada
// pertanyaan lintas teknologi — "cssr per region 2g, 4g, 5g" mengeluarkan
// `cssr` dua kali. Sebelum normalisasi ini, satu kebiasaan sepele model
// berubah jadi dua panggilan LLM yang dua-duanya ditolak, lalu jalan buntu
// "bisa diperjelas?" untuk pertanyaan yang pemetaannya sudah BENAR.
//
// Terukur di layar user: 126 detik terbuang, nol SQL.
func TestNormalizeIntentMetricKembar(t *testing.T) {
	intent := &QueryIntent{
		Metrics:    []string{"cssr", "cssr", "payload_mbyte", "cssr"},
		Dimensions: []string{"region", "region"},
		TimeGrain:  "day",
		DateFrom:   "2023-12-01",
		DateTo:     "2023-12-31",
		OrderBy: []OrderSpec{
			{Field: "cssr", Dir: "desc"},
			{Field: "cssr", Dir: "asc"},
		},
	}

	NormalizeIntent(intent)

	if want := []string{"cssr", "payload_mbyte"}; !reflect.DeepEqual(intent.Metrics, want) {
		t.Errorf("metrics: dapat %v, mau %v", intent.Metrics, want)
	}
	if want := []string{"region"}; !reflect.DeepEqual(intent.Dimensions, want) {
		t.Errorf("dimensions: dapat %v, mau %v", intent.Dimensions, want)
	}
	// Yang pertama menang: ORDER BY dievaluasi kiri-ke-kanan, klausa kedua
	// untuk field yang sama tidak pernah berpengaruh.
	if len(intent.OrderBy) != 1 || intent.OrderBy[0].Dir != "desc" {
		t.Errorf("order_by: dapat %+v, mau satu klausa dir=desc", intent.OrderBy)
	}
}

// TestNormalizeIntentTidakPernahNull mengunci kontrak JSON ke frontend.
//
// Slice nil di Go menjadi `null`, bukan `[]`. `filters` dan `order_by` tidak
// ada di daftar `required` JSON Schema, jadi model boleh menghilangkannya —
// dan setelah reasoning dimatikan itu terjadi pada SETIAP pertanyaan tanpa
// filter. Frontend lalu mati dengan
// "Cannot read properties of null (reading 'length')".
func TestNormalizeIntentTidakPernahNull(t *testing.T) {
	// Persis bentuk yang keluar saat model menghilangkan field opsional.
	intent := &QueryIntent{
		Metrics:   []string{"cssr"},
		TimeGrain: "day",
		DateFrom:  "2023-12-01",
		DateTo:    "2023-12-31",
	}

	NormalizeIntent(intent)

	raw, err := json.Marshal(intent)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var decoded map[string]json.RawMessage
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	for _, field := range []string{"metrics", "dimensions", "filters"} {
		v, ok := decoded[field]
		if !ok {
			t.Errorf("field %q hilang dari JSON", field)
			continue
		}
		if string(v) == "null" {
			t.Errorf("%q keluar sebagai null — frontend akan mati di .length", field)
		}
	}
}

// TestNormalizeIntentLolosValidasi membuktikan rantai sebenarnya: intent yang
// tadinya DITOLAK validator sekarang lolos setelah dinormalkan.
func TestNormalizeIntentLolosValidasi(t *testing.T) {
	cat := loadCatalog(t)

	intent := QueryIntent{
		Metrics:    []string{"cssr", "cssr"},
		Dimensions: []string{"site"},
		TimeGrain:  "day",
		DateFrom:   "2023-12-01",
		DateTo:     "2023-12-31",
	}

	if err := ValidateIntent(intent, cat); err == nil {
		t.Fatal("prasyarat gagal: validator seharusnya menolak metric kembar")
	}

	NormalizeIntent(&intent)

	if err := ValidateIntent(intent, cat); err != nil {
		t.Errorf("setelah normalisasi masih ditolak: %v", err)
	}
}

// TestDedupeFiltersTidakMengubahNilaiAsli memastikan pengurutan yang dipakai
// untuk membentuk kunci tidak bocor ke data.
//
// Urutan values IKUT ke parameter query ($1, $2, ...), jadi mengurutkannya
// diam-diam akan mengubah SQL yang dihasilkan tanpa alasan.
func TestDedupeFiltersTidakMengubahNilaiAsli(t *testing.T) {
	in := []Filter{
		{Field: "region", Operator: "in", Values: []string{"zulu", "alpha"}},
		{Field: "site", Operator: "eq", Values: []string{"AMB002"}},
	}

	got := DedupeFilters(in)

	if want := []string{"zulu", "alpha"}; !reflect.DeepEqual(got[0].Values, want) {
		t.Errorf("urutan values berubah: dapat %v, mau %v", got[0].Values, want)
	}
}
