// Package catalog mendefinisikan semantic layer: metric, dimensi, filter, dan
// tabel fakta yang boleh diakses sistem.
//
// File ini adalah KONTRAK. Renderer, planner, dan frontend semua bergantung
// padanya. Perubahan di sini wajib dibarengi update di docs/CONTRACTS.md.
package catalog

// Kind menentukan cara sebuah metric di-agregasi saat naik level.
// Lihat PLAN.md §5 — ini inti kebenaran sistem.
type Kind string

const (
	// KindRatio -> nds(<num>, <den>). Selalu recompute dari kolom mentah,
	// TIDAK PERNAH avg() atas rasio yang sudah jadi.
	KindRatio Kind = "ratio"
	// KindCounter -> sum(col). Aman dijumlahkan di level mana pun.
	KindCounter Kind = "counter"
	// KindGauge -> avg/max/min(col), opsional weighted.
	KindGauge Kind = "gauge"
	// KindDerived -> ekspresi atas metric lain. DI LUAR SCOPE PoC.
	KindDerived Kind = "derived"
)

// Op adalah operator yang menggabungkan beberapa term di dalam Expr.
type Op string

const (
	OpSum     Op = "sum"
	OpProduct Op = "product"
)

// Expr merepresentasikan operasi atas SUM dari tiap kolom:
//
//	{OpSum,     [a]}       -> "sum(a)"
//	{OpSum,     [a, b]}    -> "sum(a) + sum(b)"
//	{OpProduct, [a, b, c]} -> "sum(a) * sum(b) * sum(c)"
//
// SUM selalu di dalam, operator selalu di luar. Urutan ini yang bikin naik
// level tetap benar secara matematis.
// Tag `json` WAJIB ada di semua tipe di bawah. GET /api/v1/catalog meng-encode
// struct ini apa adanya, dan tanpa tag `json` Go memakai NAMA FIELD Go —
// frontend menerima "Label"/"Aliases"/"Unit", bukan "label"/"aliases"/"unit".
// Efeknya diam: `metric.label` jadi undefined sehingga UI jatuh ke ID mentah,
// dan pencarian alias di metric picker tidak pernah cocok karena `aliases`
// selalu undefined. Terbukti di /api/v1/catalog terhadap server yang jalan.
// Term khusus di Expr.Terms. Term biasa adalah nama kolom dan dibungkus sum();
// dua ini tidak.
//
//	TermCount       -> count(*)
//	TermConstPrefix -> "@const:86400" menjadi literal 86400
//
// Ada karena sebagian KPI pembaginya bukan kolom. Contoh nyata: availability 5G
// membagi detik uptime dengan konstanta 86400 detik/hari, dan tabelnya tidak
// punya kolom denominator sama sekali.
const (
	TermCount       = "@count"
	TermConstPrefix = "@const:"
)

type Expr struct {
	Op    Op       `yaml:"op" json:"op"`
	Terms []string `yaml:"terms" json:"terms"`
}

type Metric struct {
	ID       string   `yaml:"id" json:"id"`
	Label    string   `yaml:"label" json:"label"`
	Aliases  []string `yaml:"aliases" json:"aliases"`
	AliasGen []string `yaml:"aliases_generated" json:"aliases_generated,omitempty"` // hasil LLM, belum divalidasi SME
	Category string   `yaml:"category" json:"category"`
	Table    string   `yaml:"table" json:"table"`
	Kind     Kind     `yaml:"kind" json:"kind"`
	Unit     string   `yaml:"unit" json:"unit"`

	// Kind == KindRatio
	Numerator   *Expr `yaml:"numerator" json:"numerator,omitempty"`
	Denominator *Expr `yaml:"denominator" json:"denominator,omitempty"`
	ExposeParts bool  `yaml:"expose_parts" json:"expose_parts"`

	// Kind == KindCounter | KindGauge
	Agg    string `yaml:"agg" json:"agg,omitempty"` // sum | avg | max | min
	Column string `yaml:"column" json:"column,omitempty"`
	Weight string `yaml:"weight" json:"weight,omitempty"` // opsional, gauge weighted

	// Kind == KindDerived (di luar scope PoC)
	Formula string `yaml:"formula" json:"formula,omitempty"`

	HigherIsBetter *bool  `yaml:"higher_is_better" json:"higher_is_better,omitempty"`
	Notes          string `yaml:"notes" json:"notes,omitempty"`

	// Family menandai metric yang merupakan PADANAN satu sama lain di
	// teknologi berbeda — payload 2G/4G/5G, availability 2G/4G/5G, dst.
	//
	// Dipakai HANYA oleh query lintas teknologi (UNION ALL): nama family jadi
	// nama kolom keluaran yang sama di semua cabang, sehingga baris 2G dan 4G
	// berjejer di kolom `payload` yang sama.
	//
	// Kosong = metric ini tidak punya padanan lintas teknologi dan tidak bisa
	// ikut query gabungan. Itu default yang aman: menebak padanan lebih
	// berbahaya daripada menolak. Contoh nyata yang SENGAJA tidak diberi
	// family: user_dl_throughput_kbps (4G, kbps) dan user_dl_throughput_5g
	// (5G, Mbps) — menggabungkannya berarti mencampur dua satuan dalam satu
	// kolom tanpa ada yang kelihatan salah.
	Family string `yaml:"family" json:"family,omitempty"`
}

type Dimension struct {
	ID           string   `yaml:"id" json:"id"`
	Label        string   `yaml:"label" json:"label"`
	Aliases      []string `yaml:"aliases" json:"aliases"`
	Column       string   `yaml:"column" json:"column"`
	RequiresJoin []string `yaml:"requires_join" json:"requires_join,omitempty"`
	Level        int      `yaml:"level" json:"level"` // 1 = paling granular
	Companions   []string `yaml:"companions" json:"companions,omitempty"`
	// SelectableOnly: boleh ikut di SELECT/GROUP BY sebagai companion,
	// tapi tidak berdiri sendiri sebagai pilihan grouping user.
	SelectableOnly bool `yaml:"selectable_only" json:"selectable_only"`
}

type Filter struct {
	ID           string   `yaml:"id" json:"id"`
	Label        string   `yaml:"label" json:"label"`
	Aliases      []string `yaml:"aliases" json:"aliases"`
	Column       string   `yaml:"column" json:"column"`
	RequiresJoin []string `yaml:"requires_join" json:"requires_join,omitempty"`
	Type         string   `yaml:"type" json:"type"`           // string | number | date
	Operators    []string `yaml:"operators" json:"operators"` // eq | in | not_in | like
}

type Table struct {
	ID  string `yaml:"id" json:"id"`
	SQL string `yaml:"sql" json:"sql"`
	// Tech adalah label teknologi tabel ini ("2G"/"4G"/"5G"). Dipakai sebagai
	// nilai kolom `tech` di query lintas teknologi, dan untuk mengurutkan
	// cabang UNION supaya keluarannya deterministik.
	//
	// Ditulis eksplisit, BUKAN diturunkan dari nama tabel: menebak lewat regex
	// atas `meas_4g_daily` berarti nama tabel baru yang tidak mengikuti pola
	// diam-diam menghasilkan label kosong.
	Tech string `yaml:"tech" json:"tech,omitempty"`

	// Variant adalah sumbu KEDUA tabel fakta, ortogonal terhadap Tech:
	// "daily" | "hourly" | "bh_activeuser".
	//
	// Kenapa sumbu terpisah dan bukan tabel-tabel lepas: kolom num/denum di
	// ketiga varian IDENTIK (diverifikasi ke DB client 2026-08-04 — 2G 32
	// kolom, 4G 18, 5G 35, semuanya ada di tiap varian). Kalau varian tidak
	// jadi sumbu, tiap metric harus ditulis ulang per varian dan 55 metric
	// berubah jadi 165 entri yang wajib sinkron selamanya.
	//
	// Metric TETAP menunjuk tabel daily lewat `table:`. Tabel fisik diresolusi
	// renderer dari (Tech tabel itu, varian yang diminta intent).
	Variant string `yaml:"variant" json:"variant,omitempty"`

	// Base menunjuk tabel daily yang jadi induk varian ini.
	//
	// Kosong HANYA untuk variant: daily — tabel itu induknya sendiri.
	Base string `yaml:"base" json:"base,omitempty"`

	Alias        string         `yaml:"alias" json:"alias"`
	TimeColumn   string         `yaml:"time_column" json:"time_column"`
	TimeType     string         `yaml:"time_type" json:"time_type"`
	Grains       []string       `yaml:"grains" json:"grains"`
	DefaultJoin  string         `yaml:"default_join" json:"default_join,omitempty"`
	Description  string         `yaml:"description" json:"description,omitempty"`
	MaxRangeDays map[string]int `yaml:"max_range_days" json:"max_range_days,omitempty"`
}

type Join struct {
	ID       string   `yaml:"id" json:"id"`
	SQL      string   `yaml:"sql" json:"sql"`
	Alias    string   `yaml:"alias" json:"alias"`
	Provides []string `yaml:"provides" json:"provides"`
}

// Catalog adalah hasil load seluruh YAML, sudah tervalidasi dan ter-index.
// Immutable setelah Load. Aman dibaca konkuren.
type Catalog struct {
	Tables     map[string]Table
	Joins      map[string]Join
	Metrics    map[string]Metric
	Dimensions map[string]Dimension
	Filters    map[string]Filter

	// aliasIndex memetakan alias (lowercased, dinormalisasi) -> metric ID.
	// Dibangun saat Load. Alias yang bentrok antar metric = error saat Load.
	aliasIndex map[string]string
}

// TODO(M1): implement.
//
//	Load(dir string) (*Catalog, error)
//
// Wajib GAGAL KERAS saat boot kalau ada pelanggaran. Daftar validasi lengkap:
// docs/CONTRACTS.md §2. Ringkasnya:
//
//	1. ID metric unik lintas seluruh file
//	2. Table merujuk entri yang ada di tables.yaml
//	3. KindRatio  -> Numerator & Denominator non-nil, Terms tidak kosong
//	4. KindCounter/KindGauge -> Column & Agg terisi, Agg ∈ {sum,avg,max,min}
//	5. Tidak ada alias identik dipakai dua metric berbeda
//	6. RequiresJoin merujuk join yang ada
//	7. Companions merujuk dimensi yang ada
//	8. WARNING (bukan error): prefix dl_/ul_ tidak konsisten antara
//	   Numerator, Denominator, dan ID — script asli client punya bug seperti
//	   ini, dan tugas catalog adalah menangkapnya, bukan mewarisinya.
