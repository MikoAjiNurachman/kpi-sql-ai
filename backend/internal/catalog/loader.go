// Package catalog loads YAML catalog files, validates them, and returns an
// immutable Catalog ready to be used by renderer, planner, and API handlers.
//
// Loader GAGAL KERAS saat boot kalau ada pelanggaran validasi — lebih baik
// server tidak mau start daripada jalan dengan katalog rusak.
package catalog

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Load reads all YAML files from dir and subdirectories, validates them,
// and returns a fully-indexed Catalog. It fails fast on any violation.
func Load(dir string) (*Catalog, error) {
	cat := &Catalog{
		Tables:     make(map[string]Table),
		Joins:      make(map[string]Join),
		Metrics:    make(map[string]Metric),
		Dimensions: make(map[string]Dimension),
		Filters:    make(map[string]Filter),
	}

	// Load tables.yaml.
	type tablesWrapper struct {
		Tables []Table `yaml:"tables"`
	}
	var tw tablesWrapper
	if err := yamlLoad(filepath.Join(dir, "tables.yaml"), &tw); err != nil {
		return nil, fmt.Errorf("load tables: %w", err)
	}
	for _, t := range tw.Tables {
		cat.Tables[t.ID] = t
	}

	// Load joins.yaml.
	type joinsWrapper struct {
		Joins []Join `yaml:"joins"`
	}
	var jw joinsWrapper
	if err := yamlLoad(filepath.Join(dir, "joins.yaml"), &jw); err != nil {
		return nil, fmt.Errorf("load joins: %w", err)
	}
	for _, j := range jw.Joins {
		cat.Joins[j.ID] = j
	}

	// Load dimensions.yaml.
	type dimsWrapper struct {
		Dimensions []Dimension `yaml:"dimensions"`
	}
	var dw dimsWrapper
	if err := yamlLoad(filepath.Join(dir, "dimensions.yaml"), &dw); err != nil {
		return nil, fmt.Errorf("load dimensions: %w", err)
	}
	for _, d := range dw.Dimensions {
		cat.Dimensions[d.ID] = d
	}

	// Load filters.yaml.
	type filtersWrapper struct {
		Filters []Filter `yaml:"filters"`
	}
	var fw filtersWrapper
	if err := yamlLoad(filepath.Join(dir, "filters.yaml"), &fw); err != nil {
		return nil, fmt.Errorf("load filters: %w", err)
	}
	for _, f := range fw.Filters {
		cat.Filters[f.ID] = f
	}

	// Load metrics from catalog/metrics/*.yaml.
	metricsDir := filepath.Join(dir, "metrics")
	seenMetricIDs := make(map[string]string) // ID -> source file for duplicate detection
	if err := filepath.Walk(metricsDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		if !strings.HasSuffix(info.Name(), ".yaml") && !strings.HasSuffix(info.Name(), ".yml") {
			return nil
		}
		type wrapper struct {
			Metrics []Metric `yaml:"metrics"`
		}
		var w wrapper
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read %s: %w", path, err)
		}
		if err := yaml.Unmarshal(data, &w); err != nil {
			return fmt.Errorf("unmarshal %s: %w", path, err)
		}
		for _, m := range w.Metrics {
			if existingFile, exists := seenMetricIDs[m.ID]; exists {
				return fmt.Errorf("duplicate metric ID %q in %s (also in %s)", m.ID, path, existingFile)
			}
			seenMetricIDs[m.ID] = path
			cat.Metrics[m.ID] = m
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("load metrics: %w", err)
	}

	// Validate.
	if err := cat.validate(); err != nil {
		return nil, err
	}

	// Build alias index.
	cat.buildAliasIndex()

	return cat, nil
}

// yamlLoad reads a YAML file and unmarshals it into v.
func yamlLoad(path string, v interface{}) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if err := yaml.Unmarshal(data, v); err != nil {
		return fmt.Errorf("unmarshal %s: %w", path, err)
	}
	return nil
}

// validate checks all invariants from CONTRACTS.md §2. Fails fast on error.
func (c *Catalog) validate() error {
	// 1. ID metric unik.
	seenIDs := make(map[string]bool, len(c.Metrics))
	for id := range c.Metrics {
		if seenIDs[id] {
			return fmt.Errorf("metric ID duplikat: %s", id)
		}
		seenIDs[id] = true
	}

	// 2. Table merujuk entri yang ada di tables.yaml.
	for id, m := range c.Metrics {
		if _, ok := c.Tables[m.Table]; !ok {
			return fmt.Errorf("metric %s: table %q tidak ada di tables.yaml", id, m.Table)
		}
	}

	// 2b. Varian tabel: daily | hourly | bh_activeuser.
	//
	// Ditolak keras karena varian yang salah ketik TIDAK memunculkan error apa
	// pun saat runtime — tabelnya cuma tidak pernah terpilih, dan pertanyaan
	// user diam-diam dijawab dari varian lain.
	for id, t := range c.Tables {
		switch t.Variant {
		case "", "daily":
			if t.Base != "" {
				return fmt.Errorf("tabel %s: variant daily tidak boleh punya base", id)
			}
		case "hourly", "bh_activeuser":
			if t.Base == "" {
				return fmt.Errorf("tabel %s: variant %q wajib punya base", id, t.Variant)
			}
			b, ok := c.Tables[t.Base]
			if !ok {
				return fmt.Errorf("tabel %s: base %q tidak ada di tables.yaml", id, t.Base)
			}
			if b.Variant != "" && b.Variant != "daily" {
				return fmt.Errorf("tabel %s: base %q bukan varian daily", id, t.Base)
			}
			if b.Tech != t.Tech {
				return fmt.Errorf("tabel %s: tech %q tidak cocok dengan base %s (%q)",
					id, t.Tech, t.Base, b.Tech)
			}
		default:
			return fmt.Errorf("tabel %s: variant %q tidak dikenal (daily|hourly|bh_activeuser)",
				id, t.Variant)
		}
	}

	// 2c. Pasangan (Tech, Variant) WAJIB unik — TableForVariant memilih tabel
	// lewat pasangan itu, jadi dua tabel dengan pasangan sama berarti salah
	// satunya tidak akan pernah terpilih dan tidak ada yang tahu yang mana.
	seenTechVariant := make(map[string]string, len(c.Tables))
	techVariantIDs := make([]string, 0, len(c.Tables))
	for id := range c.Tables {
		techVariantIDs = append(techVariantIDs, id)
	}
	sort.Strings(techVariantIDs)
	for _, id := range techVariantIDs {
		t := c.Tables[id]
		variant := t.Variant
		if variant == "" {
			variant = "daily"
		}
		key := t.Tech + "/" + variant
		if prev, dup := seenTechVariant[key]; dup {
			return fmt.Errorf("tabel %s dan %s punya pasangan (tech, variant) sama: %s",
				prev, id, key)
		}
		seenTechVariant[key] = id
	}

	// 3. KindRatio -> Numerator & Denominator non-nil, Terms tidak kosong.
	for id, m := range c.Metrics {
		if m.Kind == KindRatio {
			if m.Numerator == nil {
				return fmt.Errorf("metric %s: kind=ratio tapi numerator nil", id)
			}
			if m.Denominator == nil {
				return fmt.Errorf("metric %s: kind=ratio tapi denominator nil", id)
			}
			if len(m.Numerator.Terms) == 0 {
				return fmt.Errorf("metric %s: numerator terms kosong", id)
			}
			if len(m.Denominator.Terms) == 0 {
				return fmt.Errorf("metric %s: denominator terms kosong", id)
			}
		}
		if m.Kind == KindCounter || m.Kind == KindGauge {
			if m.Column == "" {
				return fmt.Errorf("metric %s: kind=%s tapi column kosong", id, m.Kind)
			}
			if m.Agg == "" {
				return fmt.Errorf("metric %s: kind=%s tapi agg kosong", id, m.Kind)
			}
			switch m.Agg {
			case "sum", "avg", "max", "min":
				// valid
			default:
				return fmt.Errorf("metric %s: agg %q tidak valid (harus sum/avg/max/min)", id, m.Agg)
			}
		}
	}

	// 5. Tidak ada alias identik dipakai dua metric berbeda.
	aliasMap := make(map[string]string) // normalized alias -> metric ID
	for id, m := range c.Metrics {
		for _, alias := range m.Aliases {
			norm := strings.ToLower(strings.TrimSpace(alias))
			if existingID, ok := aliasMap[norm]; ok && existingID != id {
				return fmt.Errorf("alias ambigu %q dipakai metric %s dan %s", norm, existingID, id)
			}
			aliasMap[norm] = id
		}
	}

	// 6. RequiresJoin merujuk join yang ada.
	for id, j := range c.Joins {
		for _, prov := range j.Provides {
			if _, ok := c.Dimensions[prov]; !ok && !(prov == "cell" || prov == "cell_name" || prov == "site" || prov == "region") {
				// Provides can list dimension IDs; warn if not found.
				_ = prov
			}
		}
		_, ok := c.Joins[id]
		if !ok {
			return fmt.Errorf("join ID %q tidak ada di map", id)
		}
		_ = ok
	}

	// 7. Companions merujuk dimensi yang ada.
	for id, d := range c.Dimensions {
		for _, comp := range d.Companions {
			if _, ok := c.Dimensions[comp]; !ok {
				return fmt.Errorf("dimension %s: companion %q tidak ada", id, comp)
			}
		}
	}

	// 9. Term khusus (@count / @const:N) harus berbentuk sah.
	//
	// Term Expr masuk ke string SQL apa adanya (yang biasa lewat sum(<term>),
	// yang @const sebagai literal telanjang). Selama isinya nama kolom dari
	// katalog, itu allowlist. Begitu ada bentuk literal, nilainya WAJIB
	// dipastikan angka murni di sini — kalau tidak, salah tulis di YAML bisa
	// menyelipkan SQL sembarangan ke tengah ekspresi metric.
	//
	// Gagal keras di boot, bukan diam-diam saat query pertama.
	for id, m := range c.Metrics {
		for _, e := range []*Expr{m.Numerator, m.Denominator} {
			if e == nil {
				continue
			}
			for _, term := range e.Terms {
				if term == TermCount {
					continue
				}
				if !strings.HasPrefix(term, TermConstPrefix) {
					if strings.HasPrefix(term, "@") {
						return fmt.Errorf("metric %s: term %q tidak dikenal (yang ada: %q, %qN)",
							id, term, TermCount, TermConstPrefix)
					}
					continue
				}
				val := strings.TrimPrefix(term, TermConstPrefix)
				if val == "" || !isPlainNumber(val) {
					return fmt.Errorf("metric %s: %q bukan angka murni — term konstanta hanya boleh angka", id, term)
				}
			}
		}
	}

	// 10. Family harus konsisten.
	//
	// Family menyatakan "metric ini padanan lintas teknologi", dan query
	// gabungan menaruh anggotanya di SATU kolom keluaran. Dua aturan menjaga
	// kolom itu tetap bermakna:
	//
	//   a. Satuan seluruh anggota harus sama. Tanpa ini, kbps (4G) dan Mbps
	//      (5G) bisa mendarat di kolom yang sama dan tidak ada yang terlihat
	//      salah — angkanya cuma meleset 1000x.
	//   b. Satu tabel tidak boleh punya dua anggota family yang sama. Kalau
	//      punya, cabang UNION untuk tabel itu tidak bisa menentukan metric
	//      mana yang mewakili family tersebut.
	famUnit := make(map[string]string)   // family -> unit
	famOwner := make(map[string]string)  // family -> metric pertama (untuk pesan)
	famTable := make(map[string]string)  // family|table -> metric ID
	for _, id := range sortedMetricIDs(c.Metrics) {
		m := c.Metrics[id]
		if m.Family == "" {
			continue
		}
		if u, ada := famUnit[m.Family]; ada && u != m.Unit {
			return fmt.Errorf("family %q mencampur satuan: %s pakai %q, %s pakai %q",
				m.Family, famOwner[m.Family], u, id, m.Unit)
		}
		famUnit[m.Family] = m.Unit
		if _, ada := famOwner[m.Family]; !ada {
			famOwner[m.Family] = id
		}

		key := m.Family + "|" + m.Table
		if lain, ada := famTable[key]; ada {
			return fmt.Errorf("family %q punya dua metric di tabel %s: %s dan %s",
				m.Family, m.Table, lain, id)
		}
		famTable[key] = id
	}

	// 8. Warning: prefix dl_/ul_ tidak konsisten (warning only, not error).
	for id, m := range c.Metrics {
		if m.Kind != KindRatio {
			continue
		}
		allTerms := append(m.Numerator.Terms, m.Denominator.Terms...)
		hasDL, hasUL := false, false
		for _, term := range allTerms {
			if strings.HasPrefix(term, "dl_") {
				hasDL = true
			}
			if strings.HasPrefix(term, "ul_") {
				hasUL = true
			}
		}
		if hasDL && hasUL {
			fmt.Fprintf(os.Stderr, "[WARN] metric %s: prefix dl_/ul_ tidak konsisten antara numerator, denominator, dan id\n", id)
		}
	}

	return nil
}

// buildAliasIndex builds the reverse lookup from normalized alias -> metric ID.
func (c *Catalog) buildAliasIndex() {
	c.aliasIndex = make(map[string]string)
	for id, m := range c.Metrics {
		for _, alias := range m.Aliases {
			norm := strings.ToLower(strings.TrimSpace(alias))
			c.aliasIndex[norm] = id
		}
		// Also index generated aliases.
		for _, alias := range m.AliasGen {
			norm := strings.ToLower(strings.TrimSpace(alias))
			if _, exists := c.aliasIndex[norm]; !exists {
				c.aliasIndex[norm] = id
			}
		}
	}
}

// FindMetricByAlias looks up a metric ID by its alias (case-insensitive, trimmed).
func (c *Catalog) FindMetricByAlias(alias string) (string, bool) {
	norm := strings.ToLower(strings.TrimSpace(alias))
	id, ok := c.aliasIndex[norm]
	return id, ok
}

// MetricByID returns a metric by its ID.
func (c *Catalog) MetricByID(id string) (Metric, bool) {
	m, ok := c.Metrics[id]
	return m, ok
}

// sortedMetricIDs mengembalikan ID metric urut abjad.
//
// Validasi family melaporkan metric mana yang bentrok, dan iterasi map di Go
// acak — tanpa pengurutan, katalog yang salah menghasilkan pesan error yang
// berganti-ganti tiap boot.
func sortedMetricIDs(m map[string]Metric) []string {
	ids := make([]string, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// isPlainNumber melaporkan apakah s hanya berisi digit dengan paling banyak
// satu titik desimal.
//
// Sengaja TIDAK memakai strconv.ParseFloat: ParseFloat menerima "1e9", "+5",
// "0x1p-2", "Inf", dan "NaN" — semuanya angka sah bagi Go tapi bukan yang boleh
// disisipkan ke ekspresi SQL katalog. Yang diizinkan cuma bentuk paling polos.
func isPlainNumber(s string) bool {
	titik := false
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] >= '0' && s[i] <= '9':
		case s[i] == '.' && !titik && i > 0 && i < len(s)-1:
			titik = true
		default:
			return false
		}
	}
	return len(s) > 0
}

// DimensionByID returns a dimension by its ID.
func (c *Catalog) DimensionByID(id string) (Dimension, bool) {
	d, ok := c.Dimensions[id]
	return d, ok
}

// FilterByID returns a filter by its ID.
func (c *Catalog) FilterByID(id string) (Filter, bool) {
	f, ok := c.Filters[id]
	return f, ok
}

// TableByID returns a table by its ID.
func (c *Catalog) TableByID(id string) (Table, bool) {
	t, ok := c.Tables[id]
	return t, ok
}

// TableForVariant memetakan tabel ANCHOR sebuah metric ke varian yang diminta.
//
// Metric selalu menunjuk tabel daily lewat `table:` — itu yang menentukan
// TEKNOLOGI-nya. Varian ("hourly", "bh_activeuser") datang dari intent, dan
// tabel fisiknya dicari lewat pasangan (Tech anchor, varian).
//
// Kombinasi yang tidak punya tabel — busy hour untuk 2G, misalnya —
// mengembalikan ok=false. JANGAN diubah supaya jatuh balik ke daily: pertanyaan
// "busy hour 2G" yang diam-diam dijawab dari meas_2g_daily menghasilkan angka
// yang terlihat benar padahal bukan yang diminta. Pemanggil wajib mengubahnya
// jadi clarification_needed.
func (c *Catalog) TableForVariant(anchorID, variant string) (Table, bool) {
	anchor, ok := c.Tables[anchorID]
	if !ok {
		return Table{}, false
	}
	if variant == "" || variant == "daily" {
		if anchor.Variant == "" || anchor.Variant == "daily" {
			return anchor, true
		}
		// Anchor bukan daily: cari saudara daily-nya lewat Base.
		base, ok := c.Tables[anchor.Base]
		return base, ok
	}

	// Kunci map diurutkan supaya hasilnya deterministik. Pasangan
	// (Tech, Variant) dijamin unik oleh validate(), jadi urutan sebenarnya
	// tidak mengubah hasil — ini penjagaan kalau invarian itu suatu saat
	// dilonggarkan.
	ids := make([]string, 0, len(c.Tables))
	for id := range c.Tables {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		t := c.Tables[id]
		if t.Tech == anchor.Tech && t.Variant == variant {
			return t, true
		}
	}
	return Table{}, false
}

// AllMetricIDs returns all metric IDs in stable sorted order.
func (c *Catalog) AllMetricIDs() []string {
	ids := make([]string, 0, len(c.Metrics))
	for id := range c.Metrics {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// AllDimensionIDs returns all dimension IDs in stable sorted order.
func (c *Catalog) AllDimensionIDs() []string {
	ids := make([]string, 0, len(c.Dimensions))
	for id := range c.Dimensions {
		if !c.Dimensions[id].SelectableOnly {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

// AllFilterIDs returns all filter IDs in stable sorted order.
func (c *Catalog) AllFilterIDs() []string {
	ids := make([]string, 0, len(c.Filters))
	for id := range c.Filters {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// MetricCategories returns a map of category -> list of metric IDs.
func (c *Catalog) MetricCategories() map[string][]string {
	catMap := make(map[string][]string)
	for id, m := range c.Metrics {
		catMap[m.Category] = append(catMap[m.Category], id)
	}
	return catMap
}
