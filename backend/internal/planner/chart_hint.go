package planner

import "regexp"

// polaChart mencocokkan kata yang meminta gambar, bukan tabel.
//
// Sengaja PREFIX (`\b` cuma di depan), bukan kata utuh: bahasa Indonesia
// menempelkan akhiran, dan "grafiknya"/"trennya"/"diagramnya" harus ikut
// tertangkap. `\b` di belakang akan melewatkan semuanya.
//
// Ambangnya sengaja longgar ke arah "kelebihan mendeteksi": tab Grafik selalu
// bisa diklik manual, jadi deteksi yang meleset ke arah true cuma membuka tab
// yang tidak diminta — sementara meleset ke arah false membuat fitur ini
// terasa tidak jalan.
var polaChart = regexp.MustCompile(
	`(?i)\b(grafik|chart|plot|diagram|kurva|bagan|visualisas|tren|trend)`)

// DetectChartRequest melaporkan apakah pertanyaan meminta hasilnya digambar.
//
// Ini MURNI soal tampilan. Tidak menyentuh QueryIntent, tidak mengubah SQL,
// dan tidak pernah menjadi alasan menolak pertanyaan.
func DetectChartRequest(question string) bool {
	return polaChart.MatchString(question)
}