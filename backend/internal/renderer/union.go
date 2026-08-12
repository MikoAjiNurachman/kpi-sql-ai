package renderer

import (
	"fmt"
	"sort"
	"strings"

	"kpi-sql-ai/backend/internal/catalog"
	"kpi-sql-ai/backend/internal/planner"
)

// Query lintas teknologi.
//
// Sampai 2026-08-01 metric dari tabel fakta berbeda ditolak mentah-mentah.
// User memakainya untuk hal yang wajar ("payload 2G, 4G, dan 5G per region"),
// jadi sekarang dirender sebagai UNION ALL dengan kolom `tech` sebagai penanda
// baris.
//
// BENTUKNYA:
//
//	select <periode> as date, n.region, '2G' as tech, <expr> as payload
//	from public.meas_2g_daily m join network_cell n on ...
//	where <sama di semua cabang> group by <periode>, n.region
//	union all
//	select ... '4G' ... from public.meas_4g_daily ...
//	order by date, region, tech
//	limit 5000
//
// TIGA HAL YANG MEMBUAT INI TETAP JUJUR:
//
//  1. Kolom keluaran dinamai FAMILY, bukan ID metric. `payload_mbyte_2g` dan
//     `payload_mbyte` mendarat di kolom `payload` yang sama. Tanpa family,
//     kolomnya tidak akan pernah sejajar.
//  2. Family hanya boleh berisi metric BERSATUAN SAMA (ditegakkan
//     catalog.Load). Kalau tidak, kbps dan Mbps bisa bercampur di satu kolom
//     tanpa gejala apa pun.
//  3. Ekspresi metric tiap cabang dirender oleh renderMetricExpression yang
//     SAMA dengan jalur satu-tabel. Jadi invarian rollup (P3) berlaku identik
//     di dalam tiap cabang — union tidak pernah menjumlahkan lintas teknologi,
//     hanya menumpuk barisnya.

// tablesOf mengembalikan tabel fakta unik dari daftar metric, urut menurut
// label Tech ("2G" < "4G" < "5G") supaya urutan cabang deterministik.
func tablesOf(metricIDs []string, cat *catalog.Catalog) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, id := range metricIDs {
		m, ok := cat.MetricByID(id)
		if !ok {
			continue
		}
		if _, dup := seen[m.Table]; dup {
			continue
		}
		seen[m.Table] = struct{}{}
		out = append(out, m.Table)
	}
	sort.Slice(out, func(i, j int) bool {
		ti, _ := cat.TableByID(out[i])
		tj, _ := cat.TableByID(out[j])
		if ti.Tech != tj.Tech {
			return ti.Tech < tj.Tech
		}
		return out[i] < out[j]
	})
	return out
}

// renderUnion membangun query gabungan lintas teknologi.
func renderUnion(intent planner.QueryIntent, cat *catalog.Catalog, tables []string) (string, string, []any, []string, error) {
	var warnings []string

	// 1. Setiap metric yang diminta WAJIB punya family. Tanpa family tidak ada
	//    nama kolom bersama, dan menebak padanan dari kemiripan nama adalah
	//    cara halus untuk menyandingkan dua KPI yang sebenarnya beda.
	families, err := familiesOf(intent.Metrics, cat)
	if err != nil {
		return "", "", nil, nil, err
	}

	// 2. Lengkapi grid family x tabel. User cukup menyebut "payload 2G dan 4G";
	//    kalau ia menyebut payload(4G) + availability(2G), yang dimaksud adalah
	//    kedua KPI itu untuk kedua teknologi.
	grid, selKosong, err := buildFamilyGrid(families, tables, cat)
	if err != nil {
		return "", "", nil, nil, err
	}
	// Padanan yang tidak ada dirender NULL, bukan menggagalkan seluruh query.
	// Peringatannya WAJIB sampai ke user: kolom NULL gampang salah dibaca
	// sebagai "nol" atau "tidak ada trafik", padahal artinya "KPI ini memang
	// tidak ada di teknologi itu".
	if len(selKosong) > 0 {
		warnings = append(warnings, fmt.Sprintf(
			"Kolom berikut diisi NULL karena KPI-nya tidak ada di teknologi tersebut: %s. "+
				"NULL di sini berarti TIDAK ADA DATANYA, bukan nol.",
			strings.Join(selKosong, "; ")))
	}

	// 3. Resolusi VARIAN per cabang, lalu cek grain.
	//
	// `tables` berisi tabel ANCHOR (daily) dari tiap metric — itu yang jadi
	// kunci grid. Tabel FISIK yang dirender bisa varian lain, dan dipetakan di
	// sini.
	//
	// Varian datang dari satu intent, jadi seluruh cabang otomatis sevarian —
	// tidak ada jalan untuk menggabungkan hourly dengan daily dalam satu union,
	// dan itu memang dilarang: keduanya beda periode, menumpuknya menghasilkan
	// kolom `period` yang artinya berbeda per baris.
	//
	// Yang bisa gagal: teknologi yang tidak punya tabel untuk varian itu (busy
	// hour 2G). Itu menggagalkan SELURUH query, bukan diam-diam menjatuhkan
	// satu cabang — kehilangan satu teknologi tanpa pemberitahuan persis
	// kegagalan yang dijaga g026.
	// Teknologi yang TIDAK punya tabel untuk varian ini dijatuhkan dari union,
	// bukan menggagalkan seluruh query — keputusan user 2026-08-04.
	// "payload 2G, 4G, 5G di busy hour" tetap dijawab untuk 4G dan 5G.
	//
	// Peringatannya WAJIB sampai ke user dan memakai bahasa yang sama dengan
	// peringatan family-kosong di atas: hasil yang kehilangan satu teknologi
	// tanpa pemberitahuan terlihat persis seperti hasil yang lengkap.
	fisik := make([]catalog.Table, 0, len(tables))
	anchors := make([]string, 0, len(tables))
	var techDijatuhkan []string
	for _, tid := range tables {
		t, ok := cat.TableForVariant(tid, intent.TableVariant)
		if !ok {
			label := tid
			if at, ok := cat.TableByID(tid); ok && at.Tech != "" {
				label = at.Tech
			}
			techDijatuhkan = append(techDijatuhkan, label)
			continue
		}
		if !isGrainSupported(t.Grains, intent.TimeGrain) {
			return "", "", nil, nil, fmt.Errorf("grain %q tidak didukung tabel %s (yang ada: %v)",
				intent.TimeGrain, t.ID, t.Grains)
		}
		fisik = append(fisik, t)
		anchors = append(anchors, tid)
	}
	if len(fisik) == 0 {
		return "", "", nil, nil, fmt.Errorf("%w: varian %q tidak tersedia untuk teknologi mana pun yang diminta",
			ErrVariantTidakTersedia, variantAtauDaily(intent.TableVariant))
	}
	if len(techDijatuhkan) > 0 {
		sort.Strings(techDijatuhkan)
		warnings = append(warnings, fmt.Sprintf(
			"Teknologi %s TIDAK ikut di hasil: varian %q tidak tersedia untuk teknologi itu. "+
				"Angka di bawah hanya mencakup %s.",
			strings.Join(techDijatuhkan, " dan "), variantAtauDaily(intent.TableVariant),
			strings.Join(techYangIkut(fisik), " dan ")))
	}
	tables = anchors

	// 4. Dimensi, join, dan WHERE dibangun SEKALI lalu dipakai ulang di semua
	//    cabang — termasuk parameternya. Itu sebabnya $1/$2 merujuk argumen
	//    yang sama di tiap cabang dan args tidak berlipat.
	dimColumns := buildDimensionColumns(intent.Dimensions, cat)
	joins := collectJoins(intent.Dimensions, intent.Filters, cat)

	var args []any
	// Semua cabang sevarian, jadi kolom & tipe waktunya identik — cabang mana
	// pun sah jadi sampel.
	sampleTable := fisik[0]
	whereParts := []string{buildTimeWhere(sampleTable.TimeColumn, sampleTable.TimeType)}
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
		if w != "" {
			whereParts = append(whereParts, w)
		}
		// Filter tech menyaring kolom yang KONSTAN per tabel fakta, jadi di
		// query gabungan ia menghapus seluruh cabang yang tidak cocok — bukan
		// menyempitkan hasil seperti yang user kira.
		if f.Field == "tech" {
			warnings = append(warnings, "filter `tech` dipakai bersama query lintas teknologi — "+
				"cabang teknologi lain akan mengembalikan nol baris")
		}
	}

	periodAlias := "date"
	if intent.TimeGrain != "day" {
		periodAlias = "period"
	}

	// 5. Satu cabang per tabel.
	branches := make([]string, 0, len(tables))
	for i, tid := range tables {
		// fisik[i] = tabel yang dirender, tid = kunci grid (tabel anchor).
		branch, bErr := renderBranch(fisik[i], tid, intent, cat, grid, families, dimColumns, joins, whereParts, periodAlias)
		if bErr != nil {
			return "", "", nil, nil, bErr
		}
		branches = append(branches, branch)
	}

	orderSQL, err := buildUnionOrderBy(intent, cat, periodAlias, dimColumns, families)
	if err != nil {
		return "", "", nil, nil, err
	}

	limitVal := intent.Limit
	if limitVal == 0 {
		limitVal = 5000
	}

	var sb strings.Builder
	sb.WriteString(strings.Join(branches, "\nunion all\n\n"))
	// ORDER BY dan LIMIT berlaku untuk SELURUH union, bukan cabang terakhir.
	// Di Postgres keduanya memang harus di luar, setelah cabang terakhir, dan
	// merujuk NAMA KOLOM KELUARAN — bukan ekspresi cabang.
	sb.WriteString("\norder by " + orderSQL + "\n")
	sb.WriteString(fmt.Sprintf("limit %d\n", limitVal))

	sql := sb.String()
	return sql, ReplacePlaceholders(sql, args), args, warnings, nil
}

// familiesOf mengambil family dari tiap metric, mempertahankan urutan
// kemunculan di intent dan membuang duplikat.
func familiesOf(metricIDs []string, cat *catalog.Catalog) ([]string, error) {
	seen := make(map[string]struct{})
	var out []string
	var tanpaFamily []string

	for _, id := range metricIDs {
		m, ok := cat.MetricByID(id)
		if !ok {
			return nil, fmt.Errorf("metric %q tidak ada di catalog", id)
		}
		if m.Family == "" {
			tanpaFamily = append(tanpaFamily, id)
			continue
		}
		if _, dup := seen[m.Family]; dup {
			continue
		}
		seen[m.Family] = struct{}{}
		out = append(out, m.Family)
	}

	if len(tanpaFamily) > 0 {
		sort.Strings(tanpaFamily)
		return nil, fmt.Errorf(
			"metric %s belum punya padanan di teknologi lain, jadi tidak bisa ikut query gabungan. "+
				"Tanyakan per teknologi secara terpisah",
			strings.Join(tanpaFamily, ", "))
	}
	return out, nil
}

// buildFamilyGrid memetakan family x tabel -> metric.
//
// Sel yang kosong TIDAK lagi menggagalkan render. Dulu satu padanan yang hilang
// membuat SELURUH permintaan ditolak — user yang minta payload + availability +
// PRB untuk 2G/4G/5G tidak mendapat apa pun hanya karena PRB tidak ada di 2G,
// padahal dua KPI lainnya lengkap.
//
// Sekarang sel kosong dilaporkan lewat `hilang` dan dirender sebagai NULL di
// cabang yang bersangkutan. NULL itu jujur: ia berarti "KPI ini tidak ada di
// teknologi ini", bukan sebuah angka yang salah. Daftar `hilang` wajib
// diteruskan ke user sebagai warning — lihat pemanggilnya.
func buildFamilyGrid(families, tables []string, cat *catalog.Catalog) (map[string]map[string]catalog.Metric, []string, error) {
	// Index family|table dibangun dari SELURUH katalog, bukan hanya metric yang
	// diminta: itu yang memungkinkan "payload 4G dan availability 2G" otomatis
	// melengkapi payload 2G dan availability 4G.
	index := make(map[string]catalog.Metric)
	for _, id := range sortedIDs(cat.Metrics) {
		m := cat.Metrics[id]
		if m.Family == "" {
			continue
		}
		index[m.Family+"|"+m.Table] = m
	}

	grid := make(map[string]map[string]catalog.Metric, len(families))
	var hilang []string
	for _, fam := range families {
		grid[fam] = make(map[string]catalog.Metric, len(tables))
		for _, tid := range tables {
			m, ok := index[fam+"|"+tid]
			if !ok {
				t, _ := cat.TableByID(tid)
				hilang = append(hilang, fmt.Sprintf("%s untuk %s", fam, techLabel(t, tid)))
				continue
			}
			grid[fam][tid] = m
		}
	}

	sort.Strings(hilang)
	return grid, hilang, nil
}

// techYangIkut mengembalikan label teknologi cabang yang benar-benar dirender,
// urut, untuk dipakai di pesan peringatan.
func techYangIkut(fisik []catalog.Table) []string {
	seen := make(map[string]bool, len(fisik))
	out := make([]string, 0, len(fisik))
	for _, t := range fisik {
		label := techLabel(t, t.ID)
		if label == "" || seen[label] {
			continue
		}
		seen[label] = true
		out = append(out, label)
	}
	sort.Strings(out)
	return out
}

// renderBranch membangun satu SELECT di dalam union.
//
// t adalah tabel FISIK yang dirender (bisa varian hourly / bh_activeuser),
// anchorID adalah tabel daily milik metric — dan HANYA itu yang sah jadi kunci
// `grid`. Keduanya sama persis pada varian daily; memakai t.ID sebagai kunci
// grid akan diam-diam menghasilkan kolom NULL untuk setiap family begitu
// varian non-daily dipakai.
func renderBranch(
	t catalog.Table,
	anchorID string,
	intent planner.QueryIntent,
	cat *catalog.Catalog,
	grid map[string]map[string]catalog.Metric,
	families []string,
	dimColumns []dimColumn,
	joins []catalog.Join,
	whereParts []string,
	periodAlias string,
) (string, error) {
	periodExpr := buildPeriodExpression(t.TimeColumn, t.TimeType, intent.TimeGrain)

	selectParts := []string{fmt.Sprintf("%s as %s", periodExpr, periodAlias)}
	groupByParts := []string{periodExpr}

	for _, dc := range dimColumns {
		selectParts = append(selectParts, dc.sql)
		groupByParts = append(groupByParts, dc.columnExpr)
	}

	// Kolom penanda teknologi. Literal, jadi TIDAK ikut GROUP BY.
	selectParts = append(selectParts, fmt.Sprintf("'%s' as tech", techLabel(t, t.ID)))

	for _, fam := range families {
		m, ada := grid[fam][anchorID]
		if !ada {
			// KPI ini tidak ada di teknologi cabang ini. Kolomnya TETAP
			// dikeluarkan supaya jumlah dan urutan kolom antar cabang sama —
			// UNION menuntut itu — dan diisi NULL.
			//
			// `cast(null as numeric)` bukan `null` telanjang: Postgres memberi
			// tipe `text` pada NULL tanpa anotasi, dan cabang lain menghasilkan
			// numeric. UNION dari text dan numeric langsung gagal dengan pesan
			// tipe yang membingungkan.
			selectParts = append(selectParts, "cast(null as numeric) as "+fam)
			continue
		}
		expr, _, err := renderMetricExpression(m)
		if err != nil {
			return "", fmt.Errorf("render metric %s: %w", m.ID, err)
		}
		// Alias = FAMILY, bukan m.ID. Inilah yang membuat kolom sejajar antar
		// cabang.
		//
		// expose_parts sengaja TIDAK diikutkan di query gabungan: sebuah family
		// bisa berupa ratio di satu teknologi dan counter di teknologi lain,
		// dan kolom num_/denum_ yang muncul di sebagian cabang saja membuat
		// jumlah kolom antar cabang berbeda — UNION-nya langsung gagal.
		selectParts = append(selectParts, expr+" as "+fam)
	}

	fromClause := "from " + t.SQL
	if t.Alias != "" {
		fromClause += " " + t.Alias
	}
	for _, j := range joins {
		fromClause += "\n" + j.SQL
	}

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
	return sb.String(), nil
}

// buildUnionOrderBy membangun ORDER BY untuk union.
//
// Beda dari jalur satu-tabel: di sini yang boleh dirujuk hanya NAMA KOLOM
// KELUARAN (Postgres tidak menerima ekspresi cabang di ORDER BY sebuah union),
// jadi dimensi memakai nama pendeknya dan metric memakai nama family-nya.
func buildUnionOrderBy(intent planner.QueryIntent, cat *catalog.Catalog, periodAlias string, dims []dimColumn, families []string) (string, error) {
	if len(intent.OrderBy) == 0 {
		parts := []string{periodAlias}
		for _, d := range dims {
			parts = append(parts, shortColName(d.columnExpr))
		}
		// tech paling akhir supaya baris teknologi untuk periode+dimensi yang
		// sama berkumpul dan langsung bisa dibandingkan.
		parts = append(parts, "tech")
		return strings.Join(parts, ", "), nil
	}

	adaFamily := make(map[string]struct{}, len(families))
	for _, f := range families {
		adaFamily[f] = struct{}{}
	}

	var parts []string
	for _, ob := range intent.OrderBy {
		var col string
		switch {
		case ob.Field == "date" || ob.Field == "period":
			col = periodAlias
		case ob.Field == "tech":
			col = "tech"
		default:
			if m, ok := cat.MetricByID(ob.Field); ok && m.Family != "" {
				if _, dipakai := adaFamily[m.Family]; dipakai {
					col = m.Family
				}
			}
			if col == "" {
				if d, ok := cat.DimensionByID(ob.Field); ok {
					for _, dc := range dims {
						if dc.columnExpr == d.Column {
							col = shortColName(d.Column)
							break
						}
					}
				}
			}
		}
		if col == "" {
			return "", fmt.Errorf("order_by field %q tidak ada di kolom keluaran query gabungan", ob.Field)
		}
		dir := "asc"
		if strings.EqualFold(ob.Dir, "desc") {
			dir = "desc"
		}
		parts = append(parts, col+" "+dir)
	}
	return strings.Join(parts, ", "), nil
}

// shortColName membuang prefix alias tabel: "n.region" -> "region".
//
// Nama itulah yang jadi nama kolom keluaran, dan hanya nama itu yang bisa
// dirujuk ORDER BY sebuah union.
func shortColName(col string) string {
	if i := strings.LastIndex(col, "."); i >= 0 {
		return col[i+1:]
	}
	return col
}

// techLabel mengembalikan label teknologi tabel, jatuh ke ID kalau kosong.
func techLabel(t catalog.Table, fallback string) string {
	if t.Tech != "" {
		return t.Tech
	}
	return fallback
}

func sortedIDs(m map[string]catalog.Metric) []string {
	ids := make([]string, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
