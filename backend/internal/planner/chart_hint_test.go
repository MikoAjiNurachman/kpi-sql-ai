package planner

import "testing"

func TestDetectChartRequest(t *testing.T) {
	kasus := []struct {
		q    string
		mau  bool
	}{
		// Pertanyaan biasa TIDAK boleh memicu chart.
		{"", false},
		{"payload per site desember 2023", false},
		{"CSSR sama payload per site di region PUMA, Desember 2023", false},
		{"berapa payload di sektor 2 kemarin", false},
		{"cell availability per site bulanan", false},

		// Permintaan eksplisit.
		{"grafik payload per site desember 2023", true},
		{"buatkan chart cssr per region", true},
		{"plot cssr harian", true},
		{"diagram batang payload per region", true},
		{"visualisasikan payload per site", true},

		// Akhiran bahasa Indonesia — inilah alasan polanya prefix.
		{"tampilkan grafiknya per hari", true},
		{"trennya gimana 3 bulan terakhir", true},

		// Tren/trend dua ejaan.
		{"tren payload 3 bulan terakhir", true},
		{"trend cssr per minggu", true},

		// Huruf besar tidak boleh mengubah hasil.
		{"PLOT CSSR PER SITE", true},
	}
	for _, k := range kasus {
		if got := DetectChartRequest(k.q); got != k.mau {
			t.Errorf("DetectChartRequest(%q) = %v, mau %v", k.q, got, k.mau)
		}
	}
}