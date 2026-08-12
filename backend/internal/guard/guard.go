// Package guard menyediakan lapisan keamanan SQL sebelum eksekusi.
//
// Guardrail (PLAN.md §7):
//   1. Role Postgres read-only (sudah di-setup via initdb)
//   2. Parse SQL, tolak node non-SELECT
//   3. Tolak multi-statement
//   4. EXPLAIN cost gate sebelum eksekusi
//   5. statement_timeout 60s (di-set via role + SET LOCAL)
//   6. LIMIT otomatis (default 5000)
//   7. Batas rentang tanggal per grain
package guard

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"kpi-sql-ai/backend/internal/catalog"
	"kpi-sql-ai/backend/internal/planner"
)

// Error codes untuk guardrail violations.
var (
	ErrMultiStatement   = fmt.Errorf("multi-statement query ditolak")
	ErrNonSelect        = fmt.Errorf("hanya SELECT yang diizinkan")
	ErrDangerousSQL     = fmt.Errorf("SQL berbahaya terdeteksi")
	ErrDateRangeTooWide = fmt.Errorf("rentang tanggal melebihi batas maksimum")
)

const (
	defaultLimit      = 5000
	maxStatementTime  = 60 * time.Second
	maxCostThreshold  = 5e7 // kalibrasi di data asli, mulai dari sini
	maxDayRange       = 92  // hari maksimum untuk grain day
)

// ValidateSQL checks SQL for safety before execution.
// Implements guardrails #2, #3 (PLAN.md §7).
//
// CATATAN PENTING SOAL KEKUATAN LAPISAN INI
//
// Rencana awal memakai pg_query_go (parser Postgres asli), tapi itu butuh cgo
// dan tidak terpasang di sini. Sebelumnya ada jalur kode yang MENYERUPAI parser
// asli — lengkap dengan log "full SQL parsing enabled" — padahal
// tryLoadPGQueryGo() selalu mengembalikan false dan parseToJSON() selalu error.
// Jalur itu sudah dihapus: guard yang berpura-pura lebih kuat dari kenyataannya
// lebih berbahaya daripada guard yang jujur lemah.
//
// Yang benar-benar melindungi sistem ini, berurutan dari yang terkuat:
//  1. Role Postgres read-only (deploy/initdb/01-readonly-role.sql)
//  2. SQL dibangun dari template + catalog; nilai user selalu jadi parameter $n
//  3. EXPLAIN cost gate sebelum eksekusi
//  4. Pemeriksaan tekstual di bawah ini — lapisan TERAKHIR, bukan yang utama
func ValidateSQL(sql string) error {
	trimmed := strings.TrimSpace(sql)

	if trimmed == "" {
		return fmt.Errorf("%w: SQL kosong", ErrNonSelect)
	}

	// Guard #3: Tolak multi-statement.
	if containsSemicolon(trimmed) {
		return ErrMultiStatement
	}

	return validateSQLTextual(trimmed)
}

// validateSQLTextual memeriksa bentuk SQL secara tekstual.
func validateSQLTextual(sql string) error {
	// Strip leading whitespace and comments to find the first keyword.
	firstWord := extractFirstKeyword(sql)
	if firstWord != "SELECT" {
		return fmt.Errorf("%w: ditemukan %s", ErrNonSelect, firstWord)
	}

	// Check for dangerous keywords in the SQL body.
	dangerousPatterns := []*regexp.Regexp{
		regexp.MustCompile(`(?i)\b(DROP|DELETE|UPDATE|INSERT|ALTER|CREATE|TRUNCATE|EXEC|EXECUTE)\b`),
		regexp.MustCompile(`(?i)--\s*$`),           // trailing comment
		regexp.MustCompile(`(?i)/\*.*\*/`),          // inline comment block
	}

	for _, pattern := range dangerousPatterns {
		if pattern.MatchString(sql) {
			return fmt.Errorf("%w: %s", ErrDangerousSQL, pattern.String())
		}
	}

	return nil
}

// containsSemicolon checks if the SQL contains semicolons (multi-statement).
func containsSemicolon(sql string) bool {
	// Simple check: if there's a semicolon anywhere in the SQL.
	// In practice, our renderer never produces semicolons.
	return strings.Contains(sql, ";")
}

// extractFirstKeyword returns the first SQL keyword from the query.
func extractFirstKeyword(sql string) string {
	re := regexp.MustCompile(`^\s*(?:--.*?\n|/\*.*?\*/)*\s*`)
	cleaned := re.ReplaceAllString(sql, "")

	wordRe := regexp.MustCompile(`(?i)\b([A-Z_]+)\b`)
	matches := wordRe.FindStringSubmatch(cleaned)
	if len(matches) >= 2 {
		return strings.ToUpper(matches[1])
	}
	return "UNKNOWN"
}

// SafetyConfig holds configuration for safety injections.
type SafetyConfig struct {
	Limit       int           // max rows to return (0 = use default)
	Timeout     time.Duration // statement timeout
	CostLimit   float64       // EXPLAIN cost threshold
	MaxDayRange int           // max day range per grain
}

// DefaultSafety returns a SafetyConfig with sensible defaults.
func DefaultSafety() SafetyConfig {
	return SafetyConfig{
		Limit:       defaultLimit,
		Timeout:     maxStatementTime,
		CostLimit:   maxCostThreshold,
		MaxDayRange: maxDayRange,
	}
}

// InjectSafety menerapkan batas pengaman ke intent dan mengembalikan warning
// yang perlu ditampilkan ke user.
//
// Dipanggil dari askHandler SEBELUM render, supaya user melihat batas yang
// diterapkan ("LIMIT otomatis 5000") alih-alih diam-diam mendapat data
// terpotong.
func InjectSafety(intent planner.QueryIntent, cat *catalog.Catalog) (planner.QueryIntent, []string) {
	var warnings []string
	cfg := DefaultSafety()

	// Guard #6: LIMIT otomatis.
	if intent.Limit == 0 {
		intent.Limit = cfg.Limit
		warnings = append(warnings, fmt.Sprintf(
			"LIMIT otomatis %d diterapkan — hasil bisa terpotong kalau datanya lebih banyak", cfg.Limit))
	}

	// Guard #7: peringatan dini rentang tanggal. Penolakan kerasnya ada di
	// ValidateDateRange; di sini hanya informasi.
	dateFrom, err1 := parseDate(intent.DateFrom)
	dateTo, err2 := parseDate(intent.DateTo)

	if err1 == nil && err2 == nil {
		rangeDays := dateTo.Sub(dateFrom).Hours() / 24
		maxRange := getMaxRangeForGrain(cat, intent.TimeGrain, intent.TableVariant, cfg.MaxDayRange)

		if rangeDays > float64(maxRange) {
			warnings = append(warnings, fmt.Sprintf(
				"rentang tanggal %.0f hari melebihi batas %d hari untuk grain %s",
				rangeDays, maxRange, intent.TimeGrain))
		}
	}

	return intent, warnings
}

// ValidateDateRange checks if the date range exceeds the maximum allowed.
// Returns an error if the range is too wide (hard guardrail).
// variant adalah QueryIntent.TableVariant ("" = daily). Batasnya WAJIB diambil
// dari varian yang benar-benar akan dirender — lihat getMaxRangeForGrain.
func ValidateDateRange(dateFrom, dateTo, grain, variant string, cat *catalog.Catalog) error {
	dFrom, err1 := parseDate(dateFrom)
	dTo, err2 := parseDate(dateTo)

	if err1 != nil || err2 != nil {
		return fmt.Errorf("tanggal tidak valid: %v atau %v", err1, err2)
	}

	rangeDays := dTo.Sub(dFrom).Hours() / 24
	maxRange := getMaxRangeForGrain(cat, grain, variant, maxDayRange)

	if rangeDays > float64(maxRange) {
		return fmt.Errorf("%w: %.0f hari untuk grain %s (maks %d hari)",
			ErrDateRangeTooWide, rangeDays, grain, maxRange)
	}

	return nil
}

// getMaxRangeForGrain mengambil batas rentang tanggal dari CATALOG.
//
// Sebelumnya parameter cat diterima tapi tidak pernah dipakai, dan semua grain
// dipatok 92 hari — sehingga laporan bulanan 2 tahun ditolak padahal
// tables.yaml mengizinkan 1096 hari untuk grain month.
//
// VARIAN IKUT MENENTUKAN, dan ini bukan penyempurnaan kosmetik. Dulu batasnya
// diambil paling longgar di SELURUH tabel, dan itu benar selama semua tabel
// daily. Sejak varian hourly masuk (2026-08-04), "paling longgar" berarti query
// hourly pada grain `day` mewarisi jatah 92 hari milik tabel daily — padahal
// tabel hourly sendiri membatasi 7. Diukur: ~4,8 detik per hari, jadi 92 hari
// kira-kira 7 MENIT menembak DB produksi client 6 TB.
func getMaxRangeForGrain(cat *catalog.Catalog, grain, variant string, defaultMax int) int {
	if cat == nil {
		return defaultMax
	}
	if variant == "" {
		variant = "daily"
	}
	best := 0
	for _, tbl := range cat.Tables {
		v := tbl.Variant
		if v == "" {
			v = "daily"
		}
		if v != variant {
			continue
		}
		if d, ok := tbl.MaxRangeDays[grain]; ok && d > best {
			best = d
		}
	}
	if best == 0 {
		return defaultMax
	}
	return best
}

// ExplainResult holds the output of an EXPLAIN query.
type ExplainResult struct {
	TotalCost     float64
	EstimatedRows int64
	PlanNode      string
}

// CheckCost checks if the EXPLAIN cost is within threshold.
//
// PERINGATAN — TIDAK EFEKTIF DI CITUS (diverifikasi di DB client, 2026-07-28).
//
// Database client memakai Citus. Untuk tabel terdistribusi, coordinator
// melaporkan:
//
//	Custom Scan (Citus Adaptive)  (cost=0.00..0.00 rows=100000 width=8)
//	  Task Count: 18
//
// Biaya sebenarnya terjadi di worker dan TIDAK ikut terlaporkan. Query yang
// menyapu berbulan-bulan data tetap tampil dengan total cost ~250, jauh di
// bawah threshold 5e7 — jadi gate ini praktis tidak pernah memicu.
//
// Yang benar-benar melindungi di lingkungan ini:
//   - ValidateDateRange (partition pruning; ini pertahanan UTAMA)
//   - statement_timeout di sisi server
//   - LIMIT otomatis
//
// JANGAN hapus fungsi ini — tetap berguna kalau nanti dideploy ke Postgres
// biasa. Tapi jangan diandalkan sebagai gate utama di Citus.
func CheckCost(result *ExplainResult, threshold float64) error {
	if result.TotalCost > threshold {
		return fmt.Errorf(
			"query terlalu mahal: total cost %.0f melebihi threshold %.0f",
			result.TotalCost, threshold)
	}
	return nil
}

// parseDate parses a YYYY-MM-DD date string.
func parseDate(s string) (time.Time, error) {
	return time.Parse("2006-01-02", s)
}

// ExplainResultFromJSON parses EXPLAIN (FORMAT JSON) output into ExplainResult.
//
// PENTING: Postgres mengembalikan ARRAY di level teratas, bukan objek:
//
//	[ { "Plan": { "Node Type": "...", "Total Cost": 123.4, "Plan Rows": 42, ... } } ]
//
// Versi sebelumnya unmarshal ke map dan selalu gagal, sehingga cost gate
// menolak SEMUA query alih-alih hanya yang mahal.
func ExplainResultFromJSON(jsonStr string) (*ExplainResult, error) {
	var explained []struct {
		Plan map[string]interface{} `json:"Plan"`
	}
	if err := json.Unmarshal([]byte(jsonStr), &explained); err != nil {
		return nil, fmt.Errorf("parse explain json: %w (raw: %.200s)", err, jsonStr)
	}
	if len(explained) == 0 || explained[0].Plan == nil {
		return nil, fmt.Errorf("explain json tidak berisi Plan (raw: %.200s)", jsonStr)
	}

	planNode := explained[0].Plan
	result := &ExplainResult{}

	// Nama field sesuai dokumentasi Postgres EXPLAIN.
	if totalCost, ok := planNode["Total Cost"].(float64); ok {
		result.TotalCost = totalCost
	}
	if planRows, ok := planNode["Plan Rows"].(float64); ok {
		result.EstimatedRows = int64(planRows)
	}
	result.PlanNode = buildPlanSummary(planNode)

	return result, nil
}

func buildPlanSummary(node map[string]interface{}) string {
	var parts []string
	if nodeType, ok := node["Node Type"].(string); ok {
		parts = append(parts, nodeType)
	}
	if relName, ok := node["Relation Name"].(string); ok {
		parts = append(parts, "on "+relName)
	}
	if totalCost, ok := node["Total Cost"].(float64); ok {
		parts = append(parts, fmt.Sprintf("cost=%.1f", totalCost))
	}
	if planRows, ok := node["Plan Rows"].(float64); ok {
		parts = append(parts, fmt.Sprintf("rows=%.0f", planRows))
	}
	return strings.Join(parts, " ")
}
