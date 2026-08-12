// Command catalogen mem-bootstrap KPI catalog dari script SQL yang sudah ada.
//
// Tujuannya menghemat pekerjaan manual paling besar di M1: script client berisi
// ~80 definisi KPI, dan mengetik ulang semuanya ke YAML rawan salah ketik
// justru pada nama kolom yang tidak boleh salah.
//
// Output adalah STUB, bukan katalog jadi. `label` dan `aliases` masih kasar dan
// WAJIB direview SME — kualitas alias yang menentukan kualitas retrieval.
//
// Pemakaian:
//
//	go run ./cmd/catalogen -in ../sample_query.sql -out catalog/metrics/generated.yaml
//	go run ./cmd/catalogen -in query.sql            # tulis ke stdout
package main

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
)

func main() {
	inPath := flag.String("in", "", "file SQL sumber (wajib)")
	outPath := flag.String("out", "", "file YAML tujuan (default: stdout)")
	table := flag.String("table", "meas_4g_daily", "table id untuk semua metric hasil ekstraksi")
	flag.Parse()

	if *inPath == "" {
		fmt.Fprintln(os.Stderr, "error: -in wajib diisi")
		flag.Usage()
		os.Exit(2)
	}

	raw, err := os.ReadFile(*inPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: baca %s: %v\n", *inPath, err)
		os.Exit(1)
	}

	metrics, report := extract(string(raw), *table)

	yaml := renderYAML(metrics)

	if *outPath == "" {
		fmt.Print(yaml)
	} else {
		if err := os.WriteFile(*outPath, []byte(yaml), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "error: tulis %s: %v\n", *outPath, err)
			os.Exit(1)
		}
		fmt.Fprintf(os.Stderr, "%d metric ditulis ke %s\n", len(metrics), *outPath)
	}

	report.print(os.Stderr)
}

// ---------------------------------------------------------------------------
// Model
// ---------------------------------------------------------------------------

type expr struct {
	op    string // sum | product
	terms []string
}

type metric struct {
	id          string
	kind        string // ratio | counter | gauge
	agg         string // counter/gauge
	column      string // counter/gauge
	numerator   *expr
	denominator *expr
	exposeParts bool
}

type report struct {
	extracted     int
	skipped       []string
	prefixWarn    []string
	exposedParts  int
	duplicateIDs  []string
}

func (r report) print(w *os.File) {
	fmt.Fprintf(w, "\n=== RINGKASAN ===\n")
	fmt.Fprintf(w, "metric diekstrak      : %d\n", r.extracted)
	fmt.Fprintf(w, "kolom num/denum digabung ke expose_parts: %d\n", r.exposedParts)

	if len(r.duplicateIDs) > 0 {
		fmt.Fprintf(w, "\nALIAS DUPLIKAT (%d) — katalog menolak ID ganda, pilih salah satu:\n", len(r.duplicateIDs))
		for _, d := range r.duplicateIDs {
			fmt.Fprintf(w, "  - %s\n", d)
		}
	}

	if len(r.prefixWarn) > 0 {
		fmt.Fprintf(w, "\n!! PERIKSA MANUAL — prefix dl_/ul_ tidak konsisten (%d):\n", len(r.prefixWarn))
		for _, p := range r.prefixWarn {
			fmt.Fprintf(w, "  - %s\n", p)
		}
		fmt.Fprintf(w, "  Ini pola bug copy-paste. Salah satu sudah dikonfirmasi ada di script asli\n")
		fmt.Fprintf(w, "  (ul_qpsk_modulation_scheme_usage memakai numerator dl_). JANGAN disalin\n")
		fmt.Fprintf(w, "  begitu saja — konfirmasi ke SME mana yang benar.\n")
	}

	if len(r.skipped) > 0 {
		fmt.Fprintf(w, "\nDILEWATI (%d) — bentuk ekspresi belum dikenali, tambahkan manual:\n", len(r.skipped))
		for _, s := range r.skipped {
			fmt.Fprintf(w, "  - %s\n", s)
		}
	}
}

// ---------------------------------------------------------------------------
// Ekstraksi
// ---------------------------------------------------------------------------

var (
	reSumTerm   = regexp.MustCompile(`(?i)\bsum\s*\(\s*([a-z0-9_]+)\s*\)`)
	reAggSingle = regexp.MustCompile(`(?i)^\s*(sum|avg|max|min)\s*\(\s*([a-z0-9_]+)\s*\)\s*$`)
	reAlias     = regexp.MustCompile(`(?is)^(.*?)\s+as\s+([a-z0-9_]+)\s*$`)
)

func extract(sqlText, table string) ([]metric, report) {
	var rep report

	selectList := sliceSelectList(sqlText)
	items := splitTopLevel(selectList, ',')

	// Pass 1: kumpulkan semua pasangan (alias, ekspresi).
	type entry struct{ alias, body string }
	var entries []entry
	aliasSet := make(map[string]bool)

	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		m := reAlias.FindStringSubmatch(item)
		if m == nil {
			continue // kolom dimensi seperti "m.date"
		}
		body := strings.TrimSpace(m[1])
		alias := strings.ToLower(strings.TrimSpace(m[2]))

		if strings.Contains(body, ".") && !strings.Contains(body, "(") {
			continue // kolom dimensi berkualifikasi
		}
		entries = append(entries, entry{alias, body})
		aliasSet[alias] = true
	}

	// Pass 2: kenali kolom bagian num/denum.
	//
	// Script client memakai DUA konvensi untuk hal yang sama:
	//   num_rrc_setup_sr           (prefix)
	//   call_setup_sr_qci_1_qci_5_num  (suffix)
	// Keduanya harus dikenali, kalau tidak bagian-bagian itu ikut jadi metric
	// tersendiri padahal cuma pelengkap dari rasio induknya.
	partOf := make(map[string]string) // alias bagian -> alias induk
	for a := range aliasSet {
		for _, p := range []string{"num_", "denum_"} {
			if base, ok := strings.CutPrefix(a, p); ok && aliasSet[base] {
				partOf[a] = base
			}
		}
		for _, s := range []string{"_num", "_denum"} {
			if base, ok := strings.CutSuffix(a, s); ok && aliasSet[base] {
				partOf[a] = base
			}
		}
	}

	// Pass 3: parse yang bukan bagian.
	byID := make(map[string]*metric)
	var order []string

	for _, e := range entries {
		if _, isPart := partOf[e.alias]; isPart {
			continue
		}

		parsed, err := parseBody(e.body)
		if err != nil {
			rep.skipped = append(rep.skipped, fmt.Sprintf("%s: %v", e.alias, err))
			continue
		}
		parsed.id = e.alias

		if _, dup := byID[e.alias]; dup {
			rep.duplicateIDs = append(rep.duplicateIDs, e.alias)
			continue
		}
		byID[e.alias] = parsed
		order = append(order, e.alias)

		if w := checkPrefixConsistency(parsed); w != "" {
			rep.prefixWarn = append(rep.prefixWarn, w)
		}
	}

	// Aktifkan expose_parts untuk metric yang bagian num/denum-nya ikut di-select.
	for _, base := range partOf {
		if m, ok := byID[base]; ok && m.kind == "ratio" && !m.exposeParts {
			m.exposeParts = true
			rep.exposedParts++
		}
	}

	out := make([]metric, 0, len(order))
	for _, id := range order {
		out = append(out, *byID[id])
	}
	rep.extracted = len(out)
	return out, rep
}

// sliceSelectList mengambil teks antara SELECT pertama dan FROM di level atas.
func sliceSelectList(sqlText string) string {
	clean := stripComments(sqlText)

	lower := strings.ToLower(clean)
	start := strings.Index(lower, "select")
	if start == -1 {
		return ""
	}
	start += len("select")

	depth := 0
	for i := start; i < len(clean); i++ {
		switch clean[i] {
		case '(':
			depth++
		case ')':
			depth--
		}
		if depth == 0 && i+4 <= len(clean) && strings.HasPrefix(lower[i:], "from") {
			// Pastikan "from" berdiri sendiri sebagai kata.
			if i > 0 && isWordByte(clean[i-1]) {
				continue
			}
			if i+4 < len(clean) && isWordByte(clean[i+4]) {
				continue
			}
			return clean[start:i]
		}
	}
	return clean[start:]
}

func isWordByte(b byte) bool {
	return b == '_' || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func stripComments(s string) string {
	var sb strings.Builder
	sc := bufio.NewScanner(strings.NewReader(s))
	sc.Buffer(make([]byte, 1024*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if idx := strings.Index(line, "--"); idx != -1 {
			line = line[:idx]
		}
		sb.WriteString(line)
		sb.WriteByte('\n')
	}
	return sb.String()
}

// splitTopLevel memecah string pada sep yang berada di luar tanda kurung.
func splitTopLevel(s string, sep rune) []string {
	var out []string
	depth := 0
	cur := strings.Builder{}

	for _, r := range s {
		switch r {
		case '(':
			depth++
		case ')':
			depth--
		}
		if r == sep && depth == 0 {
			out = append(out, cur.String())
			cur.Reset()
			continue
		}
		cur.WriteRune(r)
	}
	if strings.TrimSpace(cur.String()) != "" {
		out = append(out, cur.String())
	}
	return out
}

// parseBody mengklasifikasi satu ekspresi SELECT.
func parseBody(body string) (*metric, error) {
	body = strings.TrimSpace(body)
	// Buang cast eksplisit; tidak memengaruhi struktur metric.
	body = regexp.MustCompile(`::\s*[a-z ]+`).ReplaceAllString(body, "")

	if lower := strings.ToLower(body); strings.HasPrefix(lower, "nds(") {
		inner := body[len("nds(") : len(body)-1]
		sides := splitTopLevel(inner, ',')
		if len(sides) != 2 {
			return nil, fmt.Errorf("nds() butuh 2 argumen, dapat %d", len(sides))
		}
		num, err := parseExprSide(sides[0])
		if err != nil {
			return nil, fmt.Errorf("numerator: %w", err)
		}
		den, err := parseExprSide(sides[1])
		if err != nil {
			return nil, fmt.Errorf("denominator: %w", err)
		}
		return &metric{kind: "ratio", numerator: num, denominator: den}, nil
	}

	if m := reAggSingle.FindStringSubmatch(body); m != nil {
		agg := strings.ToLower(m[1])
		kind := "gauge"
		if agg == "sum" {
			kind = "counter"
		}
		return &metric{kind: kind, agg: agg, column: m[2]}, nil
	}

	return nil, fmt.Errorf("bentuk tidak dikenali: %.60s", strings.Join(strings.Fields(body), " "))
}

// parseExprSide menguraikan satu sisi nds() menjadi Expr.
func parseExprSide(s string) (*expr, error) {
	s = strings.TrimSpace(s)
	for strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") && balanced(s[1:len(s)-1]) {
		s = strings.TrimSpace(s[1 : len(s)-1])
	}

	op := "sum"
	if len(splitTopLevel(s, '*')) > 1 {
		op = "product"
	}

	terms := reSumTerm.FindAllStringSubmatch(s, -1)
	if len(terms) == 0 {
		return nil, fmt.Errorf("tidak ada sum(kolom): %.60s", strings.Join(strings.Fields(s), " "))
	}

	out := &expr{op: op}
	for _, t := range terms {
		out.terms = append(out.terms, t[1])
	}
	return out, nil
}

func balanced(s string) bool {
	depth := 0
	for _, r := range s {
		if r == '(' {
			depth++
		}
		if r == ')' {
			depth--
		}
		if depth < 0 {
			return false
		}
	}
	return depth == 0
}

// checkPrefixConsistency menandai ketidakcocokan dl_/ul_ antara ID, numerator,
// dan denominator — pola bug copy-paste yang sudah terbukti ada di script asli.
func checkPrefixConsistency(m *metric) string {
	if m.kind != "ratio" {
		return ""
	}
	dir := func(s string) string {
		switch {
		case strings.HasPrefix(s, "dl_"), strings.Contains(s, "_dl_"):
			return "dl"
		case strings.HasPrefix(s, "ul_"), strings.Contains(s, "_ul_"):
			return "ul"
		}
		return ""
	}

	want := dir(m.id)
	if want == "" {
		return ""
	}

	var mismatched []string
	for _, e := range []*expr{m.numerator, m.denominator} {
		for _, term := range e.terms {
			if d := dir(term); d != "" && d != want {
				mismatched = append(mismatched, term)
			}
		}
	}
	if len(mismatched) == 0 {
		return ""
	}
	return fmt.Sprintf("%s (alias %s) memakai kolom: %s", m.id, want, strings.Join(mismatched, ", "))
}

// ---------------------------------------------------------------------------
// Output YAML
// ---------------------------------------------------------------------------

func renderYAML(metrics []metric) string {
	var sb strings.Builder

	sb.WriteString("# DIHASILKAN OLEH cmd/catalogen — INI STUB, BUKAN KATALOG JADI.\n")
	sb.WriteString("#\n")
	sb.WriteString("# Yang sudah benar : nama kolom, struktur numerator/denominator, kind.\n")
	sb.WriteString("# Yang WAJIB direview SME:\n")
	sb.WriteString("#   - label      : masih diturunkan mekanis dari ID\n")
	sb.WriteString("#   - aliases    : ini yang menentukan kualitas retrieval. Panen istilah\n")
	sb.WriteString("#                  yang BENAR-BENAR dipakai engineer di lapangan, termasuk\n")
	sb.WriteString("#                  singkatan dan Bahasa Indonesia.\n")
	sb.WriteString("#   - unit       : ditebak dari nama kolom, sering salah\n")
	sb.WriteString("#   - category   : semua masuk 'uncategorized', pecah manual per file\n")
	sb.WriteString("#\n")
	sb.WriteString("# Baca juga peringatan prefix dl_/ul_ di output stderr sebelum dipakai.\n\n")
	sb.WriteString("metrics:\n")

	for _, m := range metrics {
		fmt.Fprintf(&sb, "  - id: %s\n", m.id)
		fmt.Fprintf(&sb, "    label: %q\n", humanize(m.id))
		fmt.Fprintf(&sb, "    aliases: [%s]\n", quotedList(guessAliases(m.id)))
		fmt.Fprintf(&sb, "    category: uncategorized\n")
		fmt.Fprintf(&sb, "    table: meas_4g_daily\n")
		fmt.Fprintf(&sb, "    kind: %s\n", m.kind)
		fmt.Fprintf(&sb, "    unit: %s\n", guessUnit(m))

		switch m.kind {
		case "ratio":
			fmt.Fprintf(&sb, "    numerator:   { op: %s, terms: [%s] }\n", m.numerator.op, strings.Join(m.numerator.terms, ", "))
			fmt.Fprintf(&sb, "    denominator: { op: %s, terms: [%s] }\n", m.denominator.op, strings.Join(m.denominator.terms, ", "))
			if m.exposeParts {
				sb.WriteString("    expose_parts: true\n")
			}
		default:
			fmt.Fprintf(&sb, "    agg: %s\n", m.agg)
			fmt.Fprintf(&sb, "    column: %s\n", m.column)
		}
		sb.WriteString("\n")
	}

	return sb.String()
}

func humanize(id string) string {
	words := strings.Split(id, "_")
	for i, w := range words {
		switch w {
		case "sr":
			words[i] = "Success Rate"
		case "dl":
			words[i] = "DL"
		case "ul":
			words[i] = "UL"
		case "cssr", "cqi", "prb", "rrc", "csfb", "ifho", "volte", "erab", "cce", "pdcch", "pusch":
			words[i] = strings.ToUpper(w)
		default:
			if w != "" {
				words[i] = strings.ToUpper(w[:1]) + w[1:]
			}
		}
	}
	return strings.Join(words, " ")
}

// guessAliases hanya memberi titik awal. Alias yang benar-benar berguna datang
// dari istilah lapangan, bukan dari pemecahan nama kolom.
func guessAliases(id string) []string {
	out := []string{strings.ReplaceAll(id, "_", " ")}
	if h := strings.ToLower(humanize(id)); h != out[0] {
		out = append(out, h)
	}
	return out
}

func guessUnit(m metric) string {
	name := m.id + " " + m.column
	switch {
	case m.kind == "ratio":
		return "percent"
	case strings.Contains(name, "mbyte"):
		return "mbyte"
	case strings.Contains(name, "kbps"):
		return "kbps"
	case strings.Contains(name, "_ms") || strings.HasSuffix(name, "delay"):
		return "ms"
	case strings.Contains(name, "erl"):
		return "erlang"
	case strings.Contains(name, "dbm"):
		return "dbm"
	case strings.Contains(name, "unit") || strings.Contains(name, "times"):
		return "count"
	default:
		return "ratio"
	}
}

func quotedList(items []string) string {
	sort.Strings(items)
	quoted := make([]string, len(items))
	for i, s := range items {
		quoted[i] = fmt.Sprintf("%q", s)
	}
	return strings.Join(quoted, ", ")
}
