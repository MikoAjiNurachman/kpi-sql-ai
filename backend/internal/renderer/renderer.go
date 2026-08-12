// Package renderer mengkonversi QueryIntent menjadi SQL yang benar secara
// deterministik dari KPI catalog.
//
// INI ADALAH INTI SISTEM (PLAN.md §5):
//   - LLM TIDAK PERNAH menulis SQL — hanya menghasilkan QueryIntent JSON
//   - Renderer mengubah QueryIntent → SQL secara deterministik
//   - Rasio naik level lewat num/denum, TIDAK pernah lewat AVG
//   - Semua nama kolom diambil VERBATIM dari catalog (allowlist)
//   - Nilai filter SELALU jadi parameter query ($1, $2, ...)
package renderer

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"kpi-sql-ai/backend/internal/catalog"
	"kpi-sql-ai/backend/internal/planner"
)

// ErrVariantTidakTersedia menandai kombinasi (teknologi, varian) yang memang
// tidak punya tabel di database client — nyatanya sekarang: busy hour untuk 2G.
//
// Sengaja jadi sentinel error, bukan pesan biasa: lapisan di atas renderer
// harus bisa membedakannya dari kegagalan render sungguhan dan mengubahnya jadi
// clarification_needed. "Busy hour tidak tersedia untuk 2G" adalah jawaban yang
// sah untuk user; "internal error" bukan.
var ErrVariantTidakTersedia = errors.New("varian tabel tidak tersedia")

// variantAtauDaily menormalkan varian kosong jadi "daily" untuk pesan error.
// Intent yang tidak menyebut varian memang berarti daily.
func variantAtauDaily(v string) string {
	if v == "" {
		return "daily"
	}
	return v
}

// Render converts a QueryIntent into a valid PostgreSQL SELECT statement.
// It is fully deterministic — same intent always produces the same SQL.
//
// Returns four values:
//   - sql: parameterized SQL with $1, $2, … placeholders (for execution)
//   - sqlDisplay: same SQL but with literal values substituted (display only)
//   - args: the argument slice for prepared-statement execution
//   - warnings: non-fatal notes shown to the user
//
// Kegagalan dikembalikan sebagai error, BUKAN sebagai warning. Versi
// sebelumnya menyelipkan error ke slice warnings dan mengembalikan SQL kosong,
// sehingga pemanggil tidak bisa membedakan "ini SQL-mu, dengan catatan" dari
// "aku menolak" — dan pesan yang sampai ke user jadi menyesatkan.
//
// warnings dipakai HANYA untuk hal yang tidak menggagalkan render.
func Render(intent planner.QueryIntent, cat *catalog.Catalog) (sql string, sqlDisplay string, args []any, warnings []string, err error) {
	// 1. Buang pengulangan SEBELUM validasi.
	//
	// Urutannya penting: ValidateIntent menolak metric kembar, jadi menormalkan
	// setelahnya berarti intent yang sebenarnya sah tetap ditolak.
	//
	// Diletakkan DI SINI, bukan cuma di planner, karena Render adalah satu-satunya
	// titik yang dilewati SEMUA jalur: /ask, /render, dan /execute. Dua yang
	// terakhir menerima intent langsung dari klien tanpa menyentuh planner sama
	// sekali, jadi pembersihan di planner saja meninggalkan dua pintu terbuka.
	//
	// `intent` diterima by value, jadi ini tidak mengubah milik pemanggil.
	planner.NormalizeIntent(&intent)

	// 2. Validate intent against catalog (allowlist, termasuk order_by).
	if err := planner.ValidateIntent(intent, cat); err != nil {
		return "", "", nil, nil, err
	}

	// 1b. Metric dari beberapa teknologi -> query gabungan (UNION ALL).
	//
	// Jalur ini TERPISAH dan sengaja tidak dicampur ke jalur satu-tabel:
	// bentuk SQL-nya berbeda (beberapa cabang, kolom `tech`, ORDER BY di luar),
	// dan menyatukan keduanya lewat if-else di dalam satu fungsi panjang adalah
	// cara tercepat membuat jalur 4G yang sudah terverifikasi ikut rusak.
	if tables := tablesOf(intent.Metrics, cat); len(tables) > 1 {
		return renderUnion(intent, cat, tables)
	}

	// 2. Determine fact table from all metrics.
	factTable, err := resolveFactTable(intent.Metrics, cat)
	if err != nil {
		return "", "", nil, nil, err
	}

	// 2b. Resolusi VARIAN.
	//
	// resolveFactTable mengembalikan tabel ANCHOR metric — selalu varian daily,
	// dan itulah yang menentukan teknologi. Varian yang diminta intent
	// (hourly / bh_activeuser) menentukan tabel FISIK-nya.
	//
	// Kombinasi yang tidak ada tabelnya ditolak di sini, tidak jatuh balik ke
	// daily. Lihat catalog.TableForVariant.
	tableDef, ok := cat.TableForVariant(factTable, intent.TableVariant)
	if !ok {
		return "", "", nil, nil, fmt.Errorf("%w: varian %q tidak tersedia untuk tabel %s",
			ErrVariantTidakTersedia, variantAtauDaily(intent.TableVariant), factTable)
	}

	// 3. Check time_grain is supported.
	if !isGrainSupported(tableDef.Grains, intent.TimeGrain) {
		return "", "", nil, nil, fmt.Errorf("grain %q tidak didukung tabel %s (yang ada: %v)",
			intent.TimeGrain, tableDef.ID, tableDef.Grains)
	}

	// 4. Collect joins needed by dimensions and filters.
	joins := collectJoins(intent.Dimensions, intent.Filters, cat)

	// 5. Build period expression.
	periodExpr := buildPeriodExpression(tableDef.TimeColumn, tableDef.TimeType, intent.TimeGrain)

	// 6. Build SELECT columns: period → dimensions (+companions) → metrics.
	var selectParts []string
	var groupByParts []string

	// Period column — alias "date" untuk day, "period" untuk sisanya.
	//
	// Grain "hour" ikut "period" karena nilainya timestamp, bukan tanggal.
	// Melabelinya "date" membuat lapisan meta di API menebak tipe yang salah.
	periodAlias := "date"
	if intent.TimeGrain != "day" {
		periodAlias = "period"
	}
	selectParts = append(selectParts, fmt.Sprintf("%s as %s", periodExpr, periodAlias))
	groupByParts = append(groupByParts, periodExpr)

	// Dimension columns (with companions).
	dimColumns := buildDimensionColumns(intent.Dimensions, cat)
	for _, dc := range dimColumns {
		selectParts = append(selectParts, dc.sql)
		groupByParts = append(groupByParts, dc.columnExpr)
	}

	// Metric expressions.
	for _, metricID := range intent.Metrics {
		metricDef, ok := cat.MetricByID(metricID)
		if !ok {
			return "", "", nil, nil, fmt.Errorf("metric %q tidak ada di catalog", metricID)
		}
		expr, alias, mErr := renderMetricExpression(metricDef)
		if mErr != nil {
			return "", "", nil, nil, fmt.Errorf("render metric %s: %w", metricID, mErr)
		}
		selectParts = append(selectParts, expr+" as "+alias)

		// Also expose parts if needed.
		if metricDef.ExposeParts && metricDef.Kind == catalog.KindRatio {
			selectParts = append(selectParts, renderExpr(metricDef.Numerator)+" as num_"+metricDef.ID)
			selectParts = append(selectParts, renderExpr(metricDef.Denominator)+" as denum_"+metricDef.ID)
		}
	}

	// 7. Build FROM clause.
	//
	// Alias tabel WAJIB ikut. Tanpa "m", setiap referensi m.date dan kondisi
	// join m.network_cell_id gagal dengan "missing FROM-clause entry for table m"
	// — artinya SELURUH SQL yang dihasilkan tidak bisa dijalankan.
	fromClause := "from " + tableDef.SQL
	if tableDef.Alias != "" {
		fromClause += " " + tableDef.Alias
	}
	for _, j := range joins {
		fromClause += "\n" + j.SQL
	}

	// 8. Build WHERE clause.
	var whereParts []string
	whereParts = append(whereParts, buildTimeWhere(tableDef.TimeColumn, tableDef.TimeType))
	args = append(args, intent.DateFrom, intent.DateTo)

	for _, f := range intent.Filters {
		filterDef, ok := cat.FilterByID(f.Field)
		if !ok {
			return "", "", nil, nil, fmt.Errorf("filter field %q tidak ada di catalog", f.Field)
		}
		w, fErr := renderFilterWhere(filterDef, f, &args)
		if fErr != nil {
			return "", "", nil, nil, fmt.Errorf("render filter %s: %w", f.Field, fErr)
		}
		// Klausa kosong tidak boleh ikut — sebelumnya string kosong tetap
		// di-append dan menghasilkan "and " menggantung (SQL syntax error).
		if w != "" {
			whereParts = append(whereParts, w)
		}
	}

	// 10. Build ORDER BY.
	orderSQL, oErr := buildOrderBy(intent, cat, periodAlias, dimColumns)
	if oErr != nil {
		return "", "", nil, nil, oErr
	}

	// 11. LIMIT.
	limitVal := intent.Limit
	if limitVal == 0 {
		limitVal = 5000 // default
	}

	// 12. Assemble final SQL with leading-comma style.
	sql = assembleSQL(selectParts, fromClause, whereParts, groupByParts, orderSQL, limitVal)

	// sqlDisplay: sama persis dengan sql tapi nilai parameter ($1, $2, …)
	// sudah diganti literal-nya agar user bisa membaca query tanpa harus
	// menebak argumen dari kolom terpisah. HANYA untuk display — JANGAN
	// pernah dieksekusi ke database.
	sqlDisplay = ReplacePlaceholders(sql, args)

	return sql, sqlDisplay, args, warnings, nil
}

// ---------- Internal helpers ----------

type dimColumn struct {
	columnExpr string
	sql        string // full column expression for SELECT (may include alias)
}

// buildDimensionColumns mengembalikan kolom dimensi beserta companion-nya,
// SUDAH di-dedup.
//
// Dedup wajib: dimensi `cell` membawa companion `site`, jadi intent
// [cell, site] tanpa dedup akan meng-emit n.site_id dua kali di SELECT dan
// GROUP BY.
func buildDimensionColumns(dimIDs []string, cat *catalog.Catalog) []dimColumn {
	var result []dimColumn
	seen := make(map[string]struct{})

	add := func(col string) {
		if _, dup := seen[col]; dup {
			return
		}
		seen[col] = struct{}{}
		result = append(result, dimColumn{columnExpr: col, sql: col})
	}

	for _, id := range dimIDs {
		dim, ok := cat.DimensionByID(id)
		if !ok {
			continue
		}
		add(dim.Column)

		for _, compID := range dim.Companions {
			if comp, ok := cat.DimensionByID(compID); ok {
				add(comp.Column)
			}
		}
	}
	return result
}

// buildPeriodExpression menghasilkan ekspresi kolom periode.
//
// timeType ikut menentukan hasilnya, bukan cuma grain. Tabel hourly memakai
// kolom `timestamp`, jadi grain "day" di sana TIDAK boleh mengembalikan kolom
// apa adanya — itu menghasilkan satu baris per JAM yang diberi label "date",
// dan user melihat 24 baris untuk hari yang sama tanpa penjelasan.
func buildPeriodExpression(timeColumn, timeType, grain string) string {
	switch grain {
	case "hour":
		// TANPA ::date. Cast itu justru membuang jamnya, dan itu satu-satunya
		// hal yang membedakan grain ini dari "day".
		return fmt.Sprintf("date_trunc('hour', %s)", timeColumn)
	case "day":
		if timeType == "timestamp" {
			return fmt.Sprintf("date_trunc('day', %s)::date", timeColumn)
		}
		return timeColumn
	case "week", "month":
		return fmt.Sprintf("date_trunc('%s', %s)::date", grain, timeColumn)
	default:
		return timeColumn
	}
}

// buildTimeWhere menghasilkan kondisi rentang waktu, memakai $1 dan $2.
//
// KENAPA BERCABANG: `between $1 and $2` benar untuk kolom `date`, tapi pada
// kolom `timestamp` argumen '2026-06-02' ditafsirkan 2026-06-02 00:00:00,
// sehingga SELURUH hari terakhir hilang dari hasil. Tidak ada error, tidak ada
// baris kosong — angkanya cuma diam-diam kurang sehari.
//
// Untuk timestamp batas atasnya dibuat EKSKLUSIF di awal hari berikutnya, bukan
// 23:59:59: pendekatan itu tetap membuang baris di detik terakhir dan pecah
// kalau kolomnya punya presisi sub-detik.
func buildTimeWhere(timeColumn, timeType string) string {
	if timeType == "timestamp" {
		return fmt.Sprintf("%s >= $1::timestamp and %s < ($2::date + interval '1 day')",
			timeColumn, timeColumn)
	}
	return fmt.Sprintf("%s between $1 and $2", timeColumn)
}

func collectJoins(dimIDs []string, filters []planner.Filter, cat *catalog.Catalog) []catalog.Join {
	joinSet := make(map[string]struct{})

	for _, id := range dimIDs {
		dim, ok := cat.DimensionByID(id)
		if !ok {
			continue
		}
		for _, jID := range dim.RequiresJoin {
			joinSet[jID] = struct{}{}
		}
	}

	for _, f := range filters {
		filterDef, ok := cat.FilterByID(f.Field)
		if !ok {
			continue
		}
		for _, jID := range filterDef.RequiresJoin {
			joinSet[jID] = struct{}{}
		}
	}

	var joins []catalog.Join
	for id := range joinSet {
		j, ok := cat.Joins[id]
		if ok {
			joins = append(joins, j)
		}
	}

	// Urut berdasarkan ID supaya output deterministik (iterasi map di Go acak).
	sort.Slice(joins, func(i, j int) bool { return joins[i].ID < joins[j].ID })
	return joins
}

// resolveFactTable menentukan satu tabel fakta dari seluruh metric yang diminta.
//
// Pesan errornya ditulis untuk DIBACA USER, bukan untuk log: askHandler
// mengubah kegagalan render menjadi `clarification_needed`, jadi teks ini
// muncul apa adanya di layar. Sejak 2G dan 5G masuk katalog (2026-07-30),
// kasus ini bukan lagi teoretis — "bandingkan payload 2G dan 4G" adalah
// pertanyaan yang wajar dan akan mendarat di sini.
func resolveFactTable(metricIDs []string, cat *catalog.Catalog) (string, error) {
	// Dikumpulkan per tabel supaya pesannya bisa menyebut metric mana ikut yang
	// mana — "metrics from [meas_2g_daily meas_4g_daily]" tidak memberi tahu user
	// apa pun yang bisa ditindaklanjuti.
	perTable := make(map[string][]string)
	var order []string
	for _, id := range metricIDs {
		m, ok := cat.MetricByID(id)
		if !ok {
			return "", fmt.Errorf("metric %s tidak ada di catalog", id)
		}
		if _, seen := perTable[m.Table]; !seen {
			order = append(order, m.Table)
		}
		perTable[m.Table] = append(perTable[m.Table], id)
	}

	switch len(order) {
	case 0:
		return "", fmt.Errorf("no fact table found for metrics")
	case 1:
		return order[0], nil
	}

	// Urut supaya pesannya deterministik.
	sort.Strings(order)
	parts := make([]string, 0, len(order))
	for _, t := range order {
		ids := perTable[t]
		sort.Strings(ids)
		parts = append(parts, fmt.Sprintf("%s (%s)", strings.Join(ids, ", "), t))
	}

	return "", fmt.Errorf(
		"metric dari teknologi berbeda tidak bisa digabung dalam satu query: %s. "+
			"Tiap teknologi punya tabel fakta sendiri, jadi satu query hanya bisa "+
			"menanyakan salah satu. Jalankan terpisah per teknologi, lalu bandingkan "+
			"hasilnya",
		strings.Join(parts, " vs "))
}

func isGrainSupported(grains []string, grain string) bool {
	for _, g := range grains {
		if g == grain {
			return true
		}
	}
	return false
}

// renderMetricExpression generates the SQL expression for a metric based on its kind.
//
// Nama kolom di-emit polos (tanpa prefix alias tabel), persis seperti script
// SQL asli client — kolom KPI hanya ada di tabel fakta, jadi tidak ambigu.
func renderMetricExpression(m catalog.Metric) (expr, alias string, err error) {
	switch m.Kind {
	case catalog.KindRatio:
		return fmt.Sprintf("nds(%s, %s)", renderExpr(m.Numerator), renderExpr(m.Denominator)), m.ID, nil

	case catalog.KindCounter:
		return fmt.Sprintf("%s(%s)", m.Agg, m.Column), m.ID, nil

	case catalog.KindGauge:
		if m.Weight != "" {
			// Weighted gauge: nds(sum(col * weight), sum(weight))
			return fmt.Sprintf("nds(sum(%s * %s), sum(%s))", m.Column, m.Weight, m.Weight), m.ID, nil
		}
		return fmt.Sprintf("%s(%s)", m.Agg, m.Column), m.ID, nil

	case catalog.KindDerived:
		// Di luar scope PoC. Ditolak eksplisit — sebelumnya mengembalikan
		// ekspresi kosong, yang menghasilkan SQL rusak " as <id>".
		return "", "", fmt.Errorf("metric kind %q belum didukung (derived di luar scope PoC)", m.Kind)

	default:
		return "", "", fmt.Errorf("metric kind %q tidak dikenal", m.Kind)
	}
}

// renderExpr renders an Expr (numerator/denominator) into SQL.
//
//	{op: sum,     terms: [a]}       -> "sum(a)"
//	{op: sum,     terms: [a, b]}    -> "sum(a) + sum(b)"
//	{op: product, terms: [a, b, c]} -> "sum(a) * sum(b) * sum(c)"
//
// SUM selalu di dalam, operator selalu di luar — urutan inilah yang membuat
// naik level tetap benar (PLAN.md P3).
//
// Dua term khusus, ditambahkan 2026-08-01 (lihat renderTerm):
//
//	{op: product, terms: ["@const:86400", "@count"]} -> "86400 * count(*)"
func renderExpr(e *catalog.Expr) string {
	if e == nil || len(e.Terms) == 0 {
		return "NULL"
	}

	parts := make([]string, 0, len(e.Terms))
	for _, term := range e.Terms {
		parts = append(parts, renderTerm(term))
	}

	if e.Op == catalog.OpProduct {
		return strings.Join(parts, " * ")
	}
	return strings.Join(parts, " + ")
}

// renderTerm mengubah satu term Expr menjadi SQL.
//
// Term biasa = nama kolom, dibungkus sum(). Ada DUA bentuk khusus, dibutuhkan
// KPI yang denominatornya bukan kolom:
//
//	"@count"        -> count(*)
//	"@const:86400"  -> 86400
//
// Kasus nyatanya availability 5G: `num_availability` berisi detik uptime dan
// pembaginya konstanta 86400 detik/hari — tidak ada kolom denominatornya di
// tabel. Tanpa dua bentuk ini, satu-satunya cara adalah memakai kolom
// `availability` yang SUDAH berupa persen, dan me-rata-ratakan rasio jadi
// persis melanggar P3.
//
// KEAMANAN: nilai @const sudah divalidasi angka murni oleh catalog.Load saat
// boot (validasi #9). Term ini datang dari YAML katalog, tidak pernah dari
// input user, dan tetap divalidasi supaya katalog yang salah tulis gagal keras
// di boot — bukan menyelipkan SQL sembarangan ke ekspresi metric.
func renderTerm(term string) string {
	switch {
	case term == catalog.TermCount:
		return "count(*)"
	case strings.HasPrefix(term, catalog.TermConstPrefix):
		return strings.TrimPrefix(term, catalog.TermConstPrefix)
	default:
		return fmt.Sprintf("sum(%s)", term)
	}
}

// renderFilterWhere membangun satu klausa WHERE.
//
// Hanya `col` (identifier dari catalog) yang masuk ke string SQL. SEMUA nilai
// selalu jadi parameter $n — tidak pernah ada string concat dari input user.
func renderFilterWhere(f catalog.Filter, filter planner.Filter, args *[]any) (string, error) {
	col := f.Column
	values := filter.Values

	if len(values) == 0 {
		return "", fmt.Errorf("operator %q butuh minimal satu nilai", filter.Operator)
	}

	placeholders := func() []string {
		startIdx := len(*args)
		parts := make([]string, len(values))
		for i, v := range values {
			*args = append(*args, v)
			parts[i] = fmt.Sprintf("$%d", startIdx+1+i)
		}
		return parts
	}

	switch filter.Operator {
	case "eq":
		*args = append(*args, values[0])
		return fmt.Sprintf("%s = $%d", col, len(*args)), nil

	case "in":
		p := placeholders()
		if len(p) == 1 {
			return fmt.Sprintf("%s = %s", col, p[0]), nil
		}
		return fmt.Sprintf("%s = any(ARRAY[%s])", col, strings.Join(p, ", ")), nil

	case "not_in":
		p := placeholders()
		return fmt.Sprintf("%s <> all(ARRAY[%s])", col, strings.Join(p, ", ")), nil

	case "like":
		*args = append(*args, values[0])
		return fmt.Sprintf("%s like $%d", col, len(*args)), nil

	default:
		return "", fmt.Errorf("operator %q tidak dikenal", filter.Operator)
	}
}

// buildOrderBy membangun klausa ORDER BY.
//
// KEAMANAN: intent.OrderBy[].Field sudah divalidasi allowlist oleh
// planner.ValidateIntent, dan di sini dipetakan ulang ke ekspresi kolom yang
// berasal dari catalog. Nilai dari intent tidak pernah masuk apa adanya.
//
// Kalau intent tidak menyebut urutan, dipakai default: periode lalu dimensi —
// laporan tanpa urutan yang stabil sulit dibaca dan sulit dibandingkan.
func buildOrderBy(intent planner.QueryIntent, cat *catalog.Catalog, periodAlias string, dims []dimColumn) (string, error) {
	if len(intent.OrderBy) == 0 {
		parts := []string{periodAlias}
		for _, d := range dims {
			parts = append(parts, d.columnExpr)
		}
		return strings.Join(parts, ", "), nil
	}

	var parts []string
	for _, ob := range intent.OrderBy {
		expr, err := resolveOrderExpr(ob.Field, intent, cat, periodAlias)
		if err != nil {
			return "", err
		}
		dir := "asc"
		if strings.EqualFold(ob.Dir, "desc") {
			dir = "desc"
		}
		parts = append(parts, expr+" "+dir)
	}
	return strings.Join(parts, ", "), nil
}

// resolveOrderExpr memetakan field ORDER BY ke ekspresi SQL dari catalog.
func resolveOrderExpr(field string, intent planner.QueryIntent, cat *catalog.Catalog, periodAlias string) (string, error) {
	if field == "date" || field == "period" {
		return periodAlias, nil
	}
	// Metric di-alias dengan ID-nya sendiri, jadi bisa dirujuk langsung.
	for _, id := range intent.Metrics {
		if id == field {
			return id, nil
		}
	}
	// Dimensi tidak punya alias — pakai ekspresi kolomnya.
	for _, id := range intent.Dimensions {
		if dim, ok := cat.DimensionByID(id); ok {
			if id == field {
				return dim.Column, nil
			}
			for _, compID := range dim.Companions {
				if compID == field {
					if comp, ok := cat.DimensionByID(compID); ok {
						return comp.Column, nil
					}
				}
			}
		}
	}
	return "", fmt.Errorf("order_by field %q tidak ada di SELECT", field)
}

// assembleSQL merangkai SQL dengan gaya leading-comma, meniru script asli
// client.
//
// Ini bukan sekadar selera: user akan membaca, memverifikasi, dan copy-paste
// SQL ini. Format yang sudah mereka kenal membuat hasilnya terasa bisa
// dipercaya — dan perbedaan gaya bikin orang ragu apakah query-nya "sama".
func assembleSQL(selectParts []string, fromClause string, whereParts []string, groupByParts []string, orderBy string, limit int) string {
	var sb strings.Builder

	for i, part := range selectParts {
		if i == 0 {
			sb.WriteString("select " + part + "\n")
		} else {
			sb.WriteString(", " + part + "\n")
		}
	}

	sb.WriteString("\n" + fromClause + "\n")

	for i, w := range whereParts {
		if i == 0 {
			sb.WriteString("\nwhere " + w + "\n")
		} else {
			sb.WriteString("and " + w + "\n")
		}
	}

	for i, g := range groupByParts {
		if i == 0 {
			sb.WriteString("\ngroup by " + g + "\n")
		} else {
			sb.WriteString(", " + g + "\n")
		}
	}

	if orderBy != "" {
		sb.WriteString("\norder by " + orderBy + "\n")
	}

	sb.WriteString(fmt.Sprintf("limit %d\n", limit))

	return sb.String()
}

// Validasi intent tinggal satu tempat: planner.ValidateIntent.
// Sebelumnya aturan yang sama ditulis dua kali dan sudah mulai menyimpang —
// versi di sini tidak memeriksa order_by maupun operator filter.
