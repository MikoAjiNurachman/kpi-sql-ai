package planner

import (
	"testing"
)

// TestSanitizeFilterValues — INI gerbangnya, bukan sekadar pembersihan.
//
// Pass perbaikan filter adalah panggilan LLM kedua yang boleh menambahkan
// filter ke intent. Tanpa gerbang ini, pass itu jadi jalan masuk baru buat
// model menaruh string karangan ke dalam WHERE — dilarang P2, dan LEBIH
// berbahaya daripada filter yang hilang: hasilnya terlihat spesifik, jadi
// tidak ada yang curiga.
func TestSanitizeFilterValues(t *testing.T) {
	q := "payload per jam hari ini filter site id UPD012, UPD001 grouping per cell name"

	kasus := []struct {
		nama string
		in   []Filter
		mau  [][]string // values per filter yang tersisa
		mauN int
	}{
		{
			nama: "semua nilai ada di pertanyaan",
			in:   []Filter{{Field: "site_id", Operator: "in", Values: []string{"UPD012", "UPD001"}}},
			mau:  [][]string{{"UPD012", "UPD001"}},
			mauN: 1,
		},
		{
			nama: "nilai karangan dibuang",
			in:   []Filter{{Field: "site_id", Operator: "in", Values: []string{"UPD012", "AMB999"}}},
			mau:  [][]string{{"UPD012"}},
			mauN: 1,
		},
		{
			nama: "semua karangan -> filter dibuang seluruhnya",
			in:   []Filter{{Field: "site_id", Operator: "in", Values: []string{"AMB999", "XYZ123"}}},
			mauN: 0,
		},
		{
			nama: "beda huruf besar-kecil tetap diterima",
			in:   []Filter{{Field: "site_id", Operator: "in", Values: []string{"upd012"}}},
			mau:  [][]string{{"upd012"}},
			mauN: 1,
		},
		{
			nama: "nilai kosong dibuang",
			in:   []Filter{{Field: "site_id", Operator: "in", Values: []string{"", "  ", "UPD001"}}},
			mau:  [][]string{{"UPD001"}},
			mauN: 1,
		},
	}

	for _, k := range kasus {
		t.Run(k.nama, func(t *testing.T) {
			got := sanitizeFilterValues(q, k.in)
			if len(got) != k.mauN {
				t.Fatalf("jumlah filter: mau %d dapat %d (%+v)", k.mauN, len(got), got)
			}
			for i, mauVals := range k.mau {
				if len(got[i].Values) != len(mauVals) {
					t.Fatalf("filter %d values: mau %v dapat %v", i, mauVals, got[i].Values)
				}
				for j, v := range mauVals {
					if got[i].Values[j] != v {
						t.Errorf("filter %d value %d: mau %q dapat %q", i, j, v, got[i].Values[j])
					}
				}
			}
		})
	}
}

// TestMergeFilters — filter dari panggilan PERTAMA selalu menang.
//
// Panggilan pertama melihat seluruh pertanyaan beserta konteks refinement;
// pass perbaikan cuma melihat teks pertanyaannya. Membiarkan yang kedua
// menimpa berarti membuang konteks yang tidak dilihatnya — misalnya filter
// region yang diwarisi dari pertanyaan sebelumnya.
func TestMergeFilters(t *testing.T) {
	asli := []Filter{{Field: "region", Operator: "in", Values: []string{"PUMA"}}}
	tambahan := []Filter{
		{Field: "region", Operator: "in", Values: []string{"SALAH"}},
		{Field: "site_id", Operator: "in", Values: []string{"UPD012"}},
	}

	got := mergeFilters(asli, tambahan)
	if len(got) != 2 {
		t.Fatalf("mau 2 filter, dapat %d: %+v", len(got), got)
	}
	if got[0].Field != "region" || got[0].Values[0] != "PUMA" {
		t.Errorf("filter asli ditimpa: %+v", got[0])
	}
	if got[1].Field != "site_id" || got[1].Values[0] != "UPD012" {
		t.Errorf("filter baru tidak ditambahkan: %+v", got[1])
	}
}

// TestMergeFiltersTanpaTambahan menjaga jalur yang paling sering dilewati:
// tidak ada yang berubah kalau tidak ada yang ditambahkan.
func TestMergeFiltersTanpaTambahan(t *testing.T) {
	asli := []Filter{{Field: "region", Operator: "in", Values: []string{"PUMA"}}}
	got := mergeFilters(asli, nil)
	if len(got) != 1 || got[0].Field != "region" {
		t.Fatalf("filter asli berubah: %+v", got)
	}
}
