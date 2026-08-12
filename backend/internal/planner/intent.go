// Package planner menerjemahkan pertanyaan bahasa manusia menjadi QueryIntent.
//
// QueryIntent adalah SATU-SATUNYA hal yang boleh dihasilkan LLM.
// LLM tidak pernah menulis SQL. Lihat PLAN.md §1 (P1).
package planner

// QueryIntent adalah kontrak antara LLM dan renderer.
//
// Semua field string yang merujuk katalog (Metrics, Dimensions, Filter.Field)
// WAJIB divalidasi terhadap Catalog sebelum diteruskan ke renderer. Jangan
// pernah percaya output LLM apa adanya, walaupun sudah pakai guided decoding.
type QueryIntent struct {
	Metrics    []string    `json:"metrics"`
	Dimensions []string    `json:"dimensions"`

	// TableVariant memilih VARIAN tabel fakta, ortogonal terhadap teknologi:
	// "" (= daily) | "daily" | "hourly" | "bh_activeuser".
	//
	// Teknologi tetap ditentukan METRIC (sufiks _2g/_5g). Varian menentukan
	// tabel mana dari teknologi itu yang dipakai. Keduanya tidak boleh
	// dicampur-adukkan: "payload 5g per jam" = metric payload_mbyte_5g
	// (teknologi) + varian hourly.
	TableVariant string `json:"table_variant,omitempty"`

	TimeGrain  string      `json:"time_grain"` // hour | day | week | month
	DateFrom   string      `json:"date_from"`  // YYYY-MM-DD (sudah di-resolve)
	DateTo     string      `json:"date_to"`    // YYYY-MM-DD (sudah di-resolve)
	Filters    []Filter    `json:"filters"`
	OrderBy    []OrderSpec `json:"order_by"`
	Limit      int         `json:"limit"`

	// Diisi planner kalau ada bagian pertanyaan yang tidak bisa dipetakan.
	// Kalau terisi, JANGAN render SQL — kembalikan pertanyaan balik ke user.
	// Lihat PLAN.md §1 (P5): kalau tidak yakin, tanya. Jangan menebak.
	ClarificationNeeded string   `json:"clarification_needed,omitempty"`
	Unmapped            []string `json:"unmapped,omitempty"`

	// Diisi server, bukan LLM. Dipakai UI untuk menawarkan pilihan saat
	// klarifikasi dan untuk menampilkan kandidat hasil retrieval.
	Suggestions []string `json:"suggestions,omitempty"`
	Candidates  []string `json:"candidates,omitempty"`
}

// IsEmpty melaporkan apakah intent belum berisi apa pun yang bisa dirender.
func (q QueryIntent) IsEmpty() bool {
	return len(q.Metrics) == 0 && len(q.Dimensions) == 0 &&
		q.TimeGrain == "" && q.DateFrom == "" && q.DateTo == ""
}

type Filter struct {
	Field    string   `json:"field"`    // filter ID dari catalog
	Operator string   `json:"operator"` // eq | in | not_in | like
	Values   []string `json:"values"`   // SELALU jadi parameter $n, tidak pernah masuk string SQL
}

type OrderSpec struct {
	Field string `json:"field"` // metric ID atau dimension ID
	Dir   string `json:"dir"`   // asc | desc
}

// BuildSchema membangun JSON Schema DINAMIS per request.
//
// Enum diisi persis ID kandidat hasil retrieval — ini teknik anti-halusinasi
// utama (PLAN.md §1 P2): model tidak punya jalur token untuk mengeluarkan
// ID yang tidak ada di enum.
func BuildSchema(candidateMetrics, dims, filters []string) map[string]any {
	// order_by.field ikut jadi identifier di SQL, jadi enum-nya harus dibatasi
	// juga — sebelumnya field ini bertipe string bebas, yang membuat P2 bocor
	// tepat di satu-satunya tempat identifier tidak berasal dari catalog.
	orderable := make([]string, 0, len(candidateMetrics)+len(dims)+2)
	orderable = append(orderable, "date", "period")
	orderable = append(orderable, candidateMetrics...)
	orderable = append(orderable, dims...)

	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"metrics": map[string]any{
				"type":     "array",
				"minItems": 1,
				"items":    map[string]any{"type": "string", "enum": candidateMetrics},
			},
			"dimensions": map[string]any{
				"type":  "array",
				"items": map[string]any{"type": "string", "enum": dims},
			},
			// table_variant SENGAJA TIDAK masuk `required`.
			//
			// Kalau wajib, model harus memutuskan varian di SETIAP pertanyaan,
			// termasuk 26 gold case yang semuanya daily — dan setiap keputusan
			// tambahan adalah peluang baru untuk salah. Sebagai field opsional,
			// pertanyaan biasa tidak menyentuhnya sama sekali dan default
			// "daily" berlaku, jadi kemampuan baru ini TIDAK bisa meregresi apa
			// yang sudah jalan.
			//
			// Kalau ternyata model jadi jarang mengeluarkannya untuk pertanyaan
			// "per jam"/"busy hour", naikkan ke `required` — tapi ukur dulu
			// dengan gold case T23, jangan diubah karena firasat.
			"table_variant": map[string]any{
				"type": "string", "enum": []string{"daily", "hourly", "bh_activeuser"},
			},
			"time_grain": map[string]any{
				"type": "string", "enum": []string{"hour", "day", "week", "month"},
			},
			// TANPA `pattern`. Dua alasan, keduanya menggagalkan request:
			//
			//  1. LM Studio mengubah JSON Schema jadi grammar GBNF, dan regex
			//     di `pattern` membuat konversi itu gagal total —
			//     "Failed to initialize samplers: failed to parse grammar"
			//     (HTTP 400 untuk SETIAP request, bukan sekadar longgar).
			//  2. Pattern YYYY-MM-DD bertentangan dengan desain kita sendiri:
			//     prompt justru meminta token relatif seperti @last_week_start
			//     supaya Go yang menghitung tanggal (LLM buruk soal kalender).
			//
			// Validasi format tetap ketat, dilakukan di resolveDates().
			"date_from": map[string]any{"type": "string"},
			"date_to":   map[string]any{"type": "string"},
			"filters": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"field":    map[string]any{"type": "string", "enum": filters},
						"operator": map[string]any{"type": "string",
							"enum": []string{"eq", "in", "not_in", "like"}},
						"values":   map[string]any{"type": "array",
							"items": map[string]any{"type": "string"}},
					},
					"required":             []string{"field", "operator", "values"},
					"additionalProperties": false,
				},
			},
			"order_by": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"field": map[string]any{"type": "string", "enum": orderable},
						"dir":   map[string]any{"type": "string", "enum": []string{"asc", "desc"}},
					},
					"required":             []string{"field", "dir"},
					"additionalProperties": false,
				},
			},
			"limit": map[string]any{"type": "integer"},
			"clarification_needed": map[string]any{"type": "string"},
		},
		"required":             []string{"metrics", "dimensions", "time_grain", "date_from", "date_to"},
		"additionalProperties": false,
	}
}
