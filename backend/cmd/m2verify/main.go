// Command m2verify menutup gate M2.
//
// Gate M2 (PLAN.md §6): "Satu SQL hasil renderer dijalankan di DB asli dan
// hasilnya dicocokkan angka per angka dengan output script manual client."
//
// Tool ini menjalankan DUA query terhadap database yang sama, dengan parameter
// yang sama:
//
//	A. SQL yang di-generate renderer dari QueryIntent
//	B. SQL tulisan tangan client (disalin verbatim dari script asli mereka,
//	   dipersempit ke 15 metric yang ada di katalog PoC)
//
// lalu membandingkan setiap sel. Kalau ada satu angka pun berbeda di luar
// toleransi floating-point, gate GAGAL.
//
// Pemakaian:
//
//	DATABASE_DSN='postgres://...' go run ./cmd/m2verify
//	DATABASE_DSN='...' go run ./cmd/m2verify -from 2023-12-01 -to 2023-12-07 -site AMB002
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"math"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"kpi-sql-ai/backend/internal/catalog"
	"kpi-sql-ai/backend/internal/planner"
	"kpi-sql-ai/backend/internal/renderer"
)

// refSQLPath menunjuk query TULISAN TANGAN CLIENT yang jadi pembanding.
//
// Dulu konstanta di file ini. Dipindah ke file supaya versi 2G/5G bisa
// ditambahkan tanpa menyentuh kode — lihat docs/QWEN_TASKS.md T17.
//
// JANGAN "dirapikan". Nilainya justru karena ini tulisan tangan client apa
// adanya; kalau dinormalisasi dulu, perbandingannya jadi tidak berarti.
var refSQLPath = flag.String("ref", "testdata/m2_ref_4g.sql",
	"file berisi query pembanding tulisan tangan client")

func loadRefSQL(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		log.Fatalf("baca query pembanding %s: %v", path, err)
	}
	if len(b) == 0 {
		log.Fatalf("query pembanding %s kosong", path)
	}
	return string(b)
}

func main() {
	log.SetFlags(0)

	from := flag.String("from", "2023-12-01", "tanggal mulai")
	to := flag.String("to", "2023-12-07", "tanggal akhir")
	site := flag.String("site", "AMB002", "site_id")
	tol := flag.Float64("tol", 1e-9, "toleransi relatif floating-point")
	flag.Parse()

	clientSQL := loadRefSQL(*refSQLPath)

	dsn := os.Getenv("DATABASE_DSN")
	if dsn == "" {
		log.Fatal("DATABASE_DSN belum diset")
	}
	catDir := os.Getenv("CATALOG_DIR")
	if catDir == "" {
		catDir = "catalog"
	}

	cat, err := catalog.Load(catDir)
	if err != nil {
		log.Fatalf("load catalog: %v", err)
	}

	// Intent yang setara dengan query client: grup per cell (yang membawa
	// companion site + cell_name), grain harian, filter satu site.
	intent := planner.QueryIntent{
		Metrics: []string{
			"rrc_setup_sr", "cssr", "e_rab_setup_sr", "e_rab_drop_rate",
			"ifho_sr", "csfb_sr", "dl_traffic_volume_mbyte", "ul_traffic_volume_mbyte",
			"payload_mbyte", "dl_prb_utilization", "cell_availability",
			"user_dl_throughput_kbps", "average_cqi", "call_drop_rate", "traffic_erl",
		},
		Dimensions: []string{"cell"},
		TimeGrain:  "day",
		DateFrom:   *from,
		DateTo:     *to,
		Filters: []planner.Filter{
			{Field: "site_id", Operator: "in", Values: []string{*site}},
		},
		Limit: 5000,
	}

	renderedSQL, sqlDisplay, args, warnings, err := renderer.Render(intent, cat)
	if err != nil {
		log.Fatalf("render: %v", err)
	}
	for _, w := range warnings {
		log.Printf("warning: %s", w)
	}

	fmt.Println("=== SQL HASIL RENDERER ===")
	fmt.Println(renderedSQL)

	fmt.Println("\n=== SQL DISPLAY (nilai literal) ===")
	fmt.Println(sqlDisplay)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		log.Fatalf("connect: %v", err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, "SET statement_timeout = '120s'"); err != nil {
		log.Printf("warning: set statement_timeout: %v", err)
	}

	fmt.Println("=== JALANKAN A (renderer) ===")
	colsA, rowsA, err := runQuery(ctx, conn, renderedSQL, args)
	if err != nil {
		log.Fatalf("query renderer: %v", err)
	}
	fmt.Printf("  %d baris, %d kolom\n", len(rowsA), len(colsA))

	fmt.Println("=== JALANKAN B (tulisan tangan client) ===")
	colsB, rowsB, err := runQuery(ctx, conn, clientSQL, []any{*from, *to, *site})
	if err != nil {
		log.Fatalf("query client: %v", err)
	}
	fmt.Printf("  %d baris, %d kolom\n", len(rowsB), len(colsB))

	fmt.Println()
	if compare(colsA, rowsA, colsB, rowsB, *tol) {
		fmt.Println("GATE M2 LOLOS — setiap angka cocok.")
		return
	}
	fmt.Println("GATE M2 TIDAK LOLOS.")
	os.Exit(1)
}

func runQuery(ctx context.Context, conn *pgx.Conn, sql string, args []any) ([]string, [][]any, error) {
	start := time.Now()
	rs, err := conn.Query(ctx, sql, args...)
	if err != nil {
		return nil, nil, err
	}
	defer rs.Close()

	fds := rs.FieldDescriptions()
	cols := make([]string, len(fds))
	for i, fd := range fds {
		cols[i] = fd.Name
	}

	var out [][]any
	for rs.Next() {
		v, err := rs.Values()
		if err != nil {
			return nil, nil, err
		}
		out = append(out, v)
	}
	if err := rs.Err(); err != nil {
		return nil, nil, err
	}
	log.Printf("  (%s)", time.Since(start).Round(time.Millisecond))
	return cols, out, nil
}

// compare mencocokkan hasil kolom-per-kolom berdasarkan NAMA kolom, bukan
// posisi — urutan kolom renderer memang beda dari script client, dan itu tidak
// masalah selama angkanya identik.
func compare(colsA []string, rowsA [][]any, colsB []string, rowsB [][]any, tol float64) bool {
	ok := true

	if len(rowsA) != len(rowsB) {
		fmt.Printf("BEDA JUMLAH BARIS: renderer=%d client=%d\n", len(rowsA), len(rowsB))
		return false
	}
	if len(rowsA) == 0 {
		fmt.Println("PERINGATAN: dua-duanya nol baris — perbandingan ini tidak membuktikan apa pun.")
		fmt.Println("Pilih rentang tanggal / site yang ADA datanya sebelum menyatakan gate lolos.")
		return false
	}

	idxA := indexOf(colsA)
	idxB := indexOf(colsB)

	// Bandingkan hanya kolom yang ada di KEDUA sisi. Renderer meng-emit
	// num_/denum_ tambahan (expose_parts) yang memang tidak ada di query client.
	var shared []string
	for _, c := range colsB {
		if _, found := idxA[c]; found {
			shared = append(shared, c)
		}
	}
	fmt.Printf("Kolom dibandingkan: %d (%s)\n", len(shared), strings.Join(shared, ", "))

	var onlyB []string
	for _, c := range colsB {
		if _, found := idxA[c]; !found {
			onlyB = append(onlyB, c)
		}
	}
	if len(onlyB) > 0 {
		fmt.Printf("PERINGATAN: kolom client yang TIDAK ada di renderer: %s\n", strings.Join(onlyB, ", "))
		ok = false
	}

	mismatch := 0
	for r := range rowsA {
		for _, c := range shared {
			va := rowsA[r][idxA[c]]
			vb := rowsB[r][idxB[c]]
			if !valuesEqual(va, vb, tol) {
				if mismatch < 20 {
					fmt.Printf("  BEDA baris %d kolom %s: renderer=%v client=%v\n", r, c, va, vb)
				}
				mismatch++
				ok = false
			}
		}
	}

	if mismatch > 0 {
		fmt.Printf("\nTotal sel berbeda: %d dari %d\n", mismatch, len(rowsA)*len(shared))
	} else {
		fmt.Printf("\n%d baris x %d kolom = %d sel, semua cocok.\n",
			len(rowsA), len(shared), len(rowsA)*len(shared))
	}
	return ok
}

func indexOf(cols []string) map[string]int {
	m := make(map[string]int, len(cols))
	for i, c := range cols {
		m[c] = i
	}
	return m
}

func valuesEqual(a, b any, tol float64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	fa, aok := toFloat(a)
	fb, bok := toFloat(b)
	if aok && bok {
		if math.IsNaN(fa) && math.IsNaN(fb) {
			return true
		}
		diff := math.Abs(fa - fb)
		if diff == 0 {
			return true
		}
		scale := math.Max(math.Abs(fa), math.Abs(fb))
		return diff/scale <= tol
	}
	return fmt.Sprint(a) == fmt.Sprint(b)
}

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int64:
		return float64(x), true
	case int32:
		return float64(x), true
	case int:
		return float64(x), true
	}
	return 0, false
}
