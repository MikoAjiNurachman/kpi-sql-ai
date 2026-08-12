// Command dbprobe memeriksa database client secara READ-ONLY sebelum apa pun
// dijalankan terhadapnya.
//
// Dipakai untuk gate M2: sebelum membandingkan angka hasil renderer dengan
// hasil manual, kita harus tahu skema, hak akses, dan ukuran data yang
// sebenarnya. Database client ~6 TB — satu query tanpa filter bisa
// menghabiskan waktu dan resource server produksi mereka.
//
// SEMUA query di sini hanya menyentuh katalog sistem (pg_class, pg_proc,
// information_schema) atau memakai LIMIT ketat. Tidak ada scan tabel penuh.
//
// Kredensial HANYA dari env var — jangan pernah ditulis ke file di repo:
//
//	DATABASE_DSN='postgres://user:pass@host:port/db?sslmode=disable' go run ./cmd/dbprobe
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

func main() {
	log.SetFlags(0)

	adhoc := flag.String("q", "", "jalankan satu query read-only lalu keluar")
	timeout := flag.Duration("timeout", 60*time.Second, "batas waktu")
	flag.Parse()
	
	dsn := os.Getenv("DATABASE_DSN")
	if dsn == "" {
		log.Fatal("DATABASE_DSN belum diset")
	}

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()

	if *adhoc != "" {
		runAdhoc(ctx, dsn, *adhoc, *timeout)
		return
	}

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		log.Fatalf("connect: %v", err)
	}
	defer conn.Close(ctx)

	// Batasi diri sendiri di level sesi. Ini database produksi client.
	if _, err := conn.Exec(ctx, "SET statement_timeout = '30s'"); err != nil {
		log.Printf("WARNING: gagal set statement_timeout: %v", err)
	}

	section("IDENTITAS & HAK AKSES")
	scalar(ctx, conn, "version()", "select version()")
	scalar(ctx, conn, "current_user", "select current_user")
	scalar(ctx, conn, "current_database", "select current_database()")
	scalar(ctx, conn, "is_superuser", "select usesuper::text from pg_user where usename = current_user")
	scalar(ctx, conn, "can_create_db", "select usecreatedb::text from pg_user where usename = current_user")
	scalar(ctx, conn, "search_path", "show search_path")

	section("SCHEMA YANG TERLIHAT")
	rows(ctx, conn, `
		select nspname
		from pg_namespace
		where nspname not like 'pg_%' and nspname <> 'information_schema'
		order by 1`)

	section("TABEL KANDIDAT (nama mengandung meas / cell / 4g)")
	rows(ctx, conn, `
		select n.nspname || '.' || c.relname
		     || '  ~rows=' || to_char(c.reltuples, 'FM999,999,999,999')
		     || '  size=' || pg_size_pretty(pg_total_relation_size(c.oid))
		from pg_class c
		join pg_namespace n on n.oid = c.relnamespace
		where c.relkind in ('r','p','v','m')
		  and n.nspname not like 'pg_%'
		  and (c.relname ilike '%meas%' or c.relname ilike '%cell%' or c.relname ilike '%4g%')
		order by pg_total_relation_size(c.oid) desc
		limit 40`)

	section("FUNGSI nds()")
	rows(ctx, conn, `
		select n.nspname || '.' || p.proname || '(' || pg_get_function_arguments(p.oid) || ')'
		     || ' -> ' || pg_get_function_result(p.oid)
		from pg_proc p
		join pg_namespace n on n.oid = p.pronamespace
		where p.proname = 'nds'`)

	section("DEFINISI nds() (kalau boleh dibaca)")
	rows(ctx, conn, `select pg_get_functiondef(p.oid) from pg_proc p where p.proname = 'nds' limit 1`)

	fmt.Println()
}

// runAdhoc menjalankan satu query. Query ditolak kalau bukan SELECT/EXPLAIN/SHOW
// — ini database produksi client, jalur ini tidak boleh bisa menulis.
func runAdhoc(ctx context.Context, dsn, q string, timeout time.Duration) {
	head := strings.ToUpper(strings.TrimSpace(q))
	if !strings.HasPrefix(head, "SELECT") && !strings.HasPrefix(head, "EXPLAIN") &&
		!strings.HasPrefix(head, "SHOW") && !strings.HasPrefix(head, "WITH") {
		log.Fatalf("ditolak: hanya SELECT/WITH/EXPLAIN/SHOW yang diizinkan")
	}
	if strings.Contains(q, ";") {
		log.Fatalf("ditolak: multi-statement")
	}

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		log.Fatalf("connect: %v", err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, fmt.Sprintf("SET statement_timeout = '%dms'", timeout.Milliseconds())); err != nil {
		log.Printf("WARNING: set statement_timeout: %v", err)
	}

	start := time.Now()
	rs, err := conn.Query(ctx, q)
	if err != nil {
		log.Fatalf("query: %v", err)
	}
	defer rs.Close()

	fds := rs.FieldDescriptions()
	names := make([]string, len(fds))
	for i, fd := range fds {
		names[i] = fd.Name
	}
	fmt.Println(strings.Join(names, " | "))
	fmt.Println(strings.Repeat("-", 100))

	n := 0
	for rs.Next() {
		vals, err := rs.Values()
		if err != nil {
			log.Fatalf("baca row: %v", err)
		}
		parts := make([]string, len(vals))
		for i, v := range vals {
			parts[i] = fmt.Sprint(v)
		}
		fmt.Println(strings.Join(parts, " | "))
		n++
	}
	if err := rs.Err(); err != nil {
		log.Fatalf("iterasi: %v", err)
	}
	fmt.Printf("\n(%d row, %s)\n", n, time.Since(start).Round(time.Millisecond))
}

func section(title string) {
	fmt.Printf("\n=== %s ===\n", title)
}

func scalar(ctx context.Context, conn *pgx.Conn, label, q string) {
	var v *string
	if err := conn.QueryRow(ctx, q).Scan(&v); err != nil {
		fmt.Printf("  %-18s ERROR: %v\n", label, err)
		return
	}
	out := "<null>"
	if v != nil {
		out = strings.SplitN(*v, "\n", 2)[0]
		if len(out) > 110 {
			out = out[:110] + "..."
		}
	}
	fmt.Printf("  %-18s %s\n", label, out)
}

func rows(ctx context.Context, conn *pgx.Conn, q string) {
	rs, err := conn.Query(ctx, q)
	if err != nil {
		fmt.Printf("  ERROR: %v\n", err)
		return
	}
	defer rs.Close()

	n := 0
	for rs.Next() {
		vals, err := rs.Values()
		if err != nil {
			fmt.Printf("  ERROR baca row: %v\n", err)
			return
		}
		parts := make([]string, 0, len(vals))
		for _, v := range vals {
			parts = append(parts, fmt.Sprint(v))
		}
		fmt.Println("  " + strings.Join(parts, " | "))
		n++
	}
	if err := rs.Err(); err != nil {
		fmt.Printf("  ERROR: %v\n", err)
		return
	}
	if n == 0 {
		fmt.Println("  (kosong)")
	}
}
