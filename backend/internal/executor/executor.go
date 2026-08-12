// Package executor menjalankan query PostgreSQL dan stream hasilnya via channel.
package executor

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"time"

	"kpi-sql-ai/backend/internal/catalog"
	"kpi-sql-ai/backend/internal/guard"
	"kpi-sql-ai/backend/internal/planner"

	"github.com/jackc/pgx/v5"
)

// Executor menjalankan query dan mengirim hasil via channel.
type Executor struct {
	cat *catalog.Catalog
	db  *pgx.Conn // koneksi read-only ke database
}

// New creates a new Executor with catalog and DB connection.
func New(cat *catalog.Catalog, db *pgx.Conn) *Executor {
	return &Executor{cat: cat, db: db}
}

// NewFromDSN creates a new Executor that opens its own DB connection from DSN.
func NewFromDSN(cat *catalog.Catalog, dsn string) (*Executor, error) {
	conn, err := pgx.Connect(context.Background(), dsn)
	if err != nil {
		return nil, fmt.Errorf("connect to database: %w", err)
	}

	log.Printf("[executor] connected to database (read-only role)")
	return &Executor{cat: cat, db: conn}, nil
}

// Close closes the database connection.
func (e *Executor) Close() error {
	if e.db != nil {
		return e.db.Close(context.Background())
	}
	return nil
}

// ExecuteResult adalah satu baris hasil query.
type ExecuteResult struct {
	Columns []ColumnMeta `json:"columns,omitempty"`
	Rows    [][]any      `json:"rows,omitempty"`
	Done    bool         `json:"done,omitempty"`
	Error   string       `json:"error,omitempty"`
}

// ColumnMeta mendeskripsikan satu kolom hasil query.
type ColumnMeta struct {
	Name string `json:"name"`
	Type string `json:"type"` // date, numeric, text, dll
	Unit string `json:"unit,omitempty"`
}

// ExecuteResultWithMeta adalah wrapper untuk SSE streaming.
type StreamEvent struct {
	Type    string      // "meta", "rows", "done", "error"
	Payload interface{}
}

// Run executes pre-rendered SQL and streams results via channel.
func (e *Executor) Run(ctx context.Context, sql string, args []any) (<-chan ExecuteResult, error) {
	results := make(chan ExecuteResult, 10)

	go func() {
		defer close(results)

		// Validate SQL safety before execution.
		if err := guard.ValidateSQL(sql); err != nil {
			results <- ExecuteResult{Error: fmt.Sprintf("guard validation failed: %v", err)}
			return
		}

		// Run EXPLAIN first to check cost.
		explainResult, err := e.explain(ctx, sql, args)
		if err != nil {
			results <- ExecuteResult{Error: fmt.Sprintf("EXPLAIN gagal: %v", err)}
			return
		}

		if err := guard.CheckCost(explainResult, guard.DefaultSafety().CostLimit); err != nil {
			results <- ExecuteResult{Error: fmt.Sprintf("query terlalu mahal: %v", err)}
			return
		}

		log.Printf("[executor] EXPLAIN %s", explainResult.PlanNode)

		queryCtx, cancel := context.WithTimeout(ctx, 65*time.Second)
		defer cancel()

		// statement_timeout di sisi server — context Go saja tidak menghentikan
		// query yang sudah berjalan di Postgres.
		if err := e.applyStatementTimeout(queryCtx, guard.DefaultSafety().Timeout); err != nil {
			results <- ExecuteResult{Error: err.Error()}
			return
		}

		rows, err := e.db.Query(queryCtx, sql, args...)
		if err != nil {
			results <- ExecuteResult{Error: fmt.Sprintf("query execution failed: %v", err)}
			return
		}
		defer rows.Close()

		// Get column metadata.
		fieldDescriptions := rows.FieldDescriptions()
		columns := make([]ColumnMeta, len(fieldDescriptions))
		for i, fd := range fieldDescriptions {
			columns[i] = ColumnMeta{
				Name: fd.Name,
				Type: pgTypeToName(fd.DataTypeOID),
			}
		}

		// Send meta event.
		results <- ExecuteResult{Columns: columns}

		// Stream rows.
		rowCount := 0
		for rows.Next() {
			values, err := rows.Values()
			if err != nil {
				results <- ExecuteResult{Error: fmt.Sprintf("row read error: %v", err)}
				return
			}

			results <- ExecuteResult{Rows: [][]any{values}}
			rowCount++

			// Check context cancellation.
			select {
			case <-queryCtx.Done():
				results <- ExecuteResult{Error: "query timeout — persempit rentang tanggal"}
				return
			default:
			}
		}

		if err := rows.Err(); err != nil {
			results <- ExecuteResult{Error: fmt.Sprintf("row iteration error: %v", err)}
			return
		}

		log.Printf("[executor] done: %d rows", rowCount)
		results <- ExecuteResult{Done: true}
	}()

	return results, nil
}

// RunWithSSE executes SQL and sends SSE events to the provided channel.
func (e *Executor) RunWithSSE(ctx context.Context, sql string, args []any, out chan<- StreamEvent) error {
	defer close(out)

	// Validate SQL safety before execution.
	if err := guard.ValidateSQL(sql); err != nil {
		out <- StreamEvent{Type: "error", Payload: map[string]string{"message": fmt.Sprintf("guard validation failed: %v", err)}}
		return fmt.Errorf("guard validation failed: %w", err)
	}

	// Run EXPLAIN first to check cost.
	explainResult, err := e.explain(ctx, sql, args)
	if err != nil {
		out <- StreamEvent{Type: "error", Payload: map[string]string{"message": fmt.Sprintf("EXPLAIN gagal: %v", err)}}
		return fmt.Errorf("explain failed: %w", err)
	}

	if err := guard.CheckCost(explainResult, guard.DefaultSafety().CostLimit); err != nil {
		out <- StreamEvent{Type: "error", Payload: map[string]string{"message": fmt.Sprintf("query terlalu mahal: %v", err)}}
		return fmt.Errorf("cost too high: %w", err)
	}

	log.Printf("[executor] EXPLAIN %s", explainResult.PlanNode)

	queryCtx, cancel := context.WithTimeout(ctx, 65*time.Second)
	defer cancel()

	// statement_timeout di sisi server (lihat applyStatementTimeout).
	if err := e.applyStatementTimeout(queryCtx, guard.DefaultSafety().Timeout); err != nil {
		out <- StreamEvent{Type: "error", Payload: map[string]string{"message": err.Error()}}
		return err
	}

	rows, err := e.db.Query(queryCtx, sql, args...)
	if err != nil {
		out <- StreamEvent{Type: "error", Payload: map[string]string{"message": fmt.Sprintf("query execution failed: %v", err)}}
		return fmt.Errorf("query execution failed: %w", err)
	}
	defer rows.Close()

	// Get column metadata.
	fieldDescriptions := rows.FieldDescriptions()
	columns := make([]ColumnMeta, len(fieldDescriptions))
	for i, fd := range fieldDescriptions {
		columns[i] = ColumnMeta{
			Name: fd.Name,
			Type: pgTypeToName(fd.DataTypeOID),
		}
	}

	// Send meta event.
	out <- StreamEvent{Type: "meta", Payload: columns}

	// Stream rows.
	rowCount := 0
	for rows.Next() {
		values, err := rows.Values()
		if err != nil {
			out <- StreamEvent{Type: "error", Payload: map[string]string{"message": fmt.Sprintf("row read error: %v", err)}}
			return fmt.Errorf("row read error: %w", err)
		}

		out <- StreamEvent{Type: "rows", Payload: values}
		rowCount++

		// Check context cancellation.
		select {
		case <-queryCtx.Done():
			out <- StreamEvent{Type: "error", Payload: map[string]string{"message": "query timeout — persempit rentang tanggal"}}
			return fmt.Errorf("query timeout")
		default:
		}
	}

	if err := rows.Err(); err != nil {
		out <- StreamEvent{Type: "error", Payload: map[string]string{"message": fmt.Sprintf("row iteration error: %v", err)}}
		return fmt.Errorf("row iteration error: %w", err)
	}

	log.Printf("[executor] done: %d rows", rowCount)
	out <- StreamEvent{Type: "done", Payload: map[string]interface{}{"row_count": rowCount}}
	return nil
}

// ExportCSV executes SQL and writes results to a CSV file.
func (e *Executor) ExportCSV(ctx context.Context, sql string, args []any, filepath string) (int64, error) {
	// Validate SQL safety before execution.
	if err := guard.ValidateSQL(sql); err != nil {
		return 0, fmt.Errorf("guard validation failed: %w", err)
	}

	queryCtx, cancel := context.WithTimeout(ctx, 65*time.Second)
	defer cancel()

	rows, err := e.db.Query(queryCtx, sql, args...)
	if err != nil {
		return 0, fmt.Errorf("query execution failed: %w", err)
	}
	defer rows.Close()

	// Get column names.
	fieldDescriptions := rows.FieldDescriptions()
	columnNames := make([]string, len(fieldDescriptions))
	for i, fd := range fieldDescriptions {
		columnNames[i] = string(fd.Name)
	}

	// Create CSV file.
	file, err := os.Create(filepath)
	if err != nil {
		return 0, fmt.Errorf("create csv file: %w", err)
	}
	defer file.Close()

	writer := csv.NewWriter(file)
	defer writer.Flush()

	// Write header.
	if err := writer.Write(columnNames); err != nil {
		return 0, fmt.Errorf("write csv header: %w", err)
	}

	// Write rows.
	rowCount := int64(0)
	for rows.Next() {
		values, err := rows.Values()
		if err != nil {
			return 0, fmt.Errorf("row read error: %w", err)
		}

		strValues := make([]string, len(values))
		for i, v := range values {
			if v == nil {
				strValues[i] = ""
			} else {
				strValues[i] = fmt.Sprintf("%v", v)
			}
		}

		if err := writer.Write(strValues); err != nil {
			return 0, fmt.Errorf("write csv row: %w", err)
		}
		rowCount++
	}

	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("row iteration error: %w", err)
	}

	log.Printf("[executor] CSV exported: %s (%d rows)", filepath, rowCount)
	return rowCount, nil
}

// explain runs EXPLAIN (FORMAT JSON) on the SQL and returns cost info.
//
// args WAJIB diteruskan: SQL hasil renderer selalu memakai placeholder
// ($1, $2, ...), dan EXPLAIN tanpa argumen gagal dengan
// "there is no parameter $1".
func (e *Executor) explain(ctx context.Context, sql string, args []any) (*guard.ExplainResult, error) {
	var resultJSON string
	err := e.db.QueryRow(ctx, "EXPLAIN (FORMAT JSON) "+sql, args...).Scan(&resultJSON)
	if err != nil {
		return nil, fmt.Errorf("explain query: %w", err)
	}

	return guard.ExplainResultFromJSON(resultJSON)
}

// applyStatementTimeout menerapkan statement_timeout di level sesi.
//
// Sebelumnya komentar mengklaim "SET LOCAL for timeout" tapi tidak ada
// statement yang benar-benar dijalankan — perlindungan cuma bergantung pada
// context deadline di sisi Go, yang tidak menghentikan query di sisi server.
// SET LOCAL butuh transaksi, jadi di luar transaksi kita pakai SET biasa.
func (e *Executor) applyStatementTimeout(ctx context.Context, d time.Duration) error {
	_, err := e.db.Exec(ctx, fmt.Sprintf("SET statement_timeout = %d", d.Milliseconds()))
	if err != nil {
		return fmt.Errorf("set statement_timeout: %w", err)
	}
	return nil
}

// pgTypeToName maps PostgreSQL type OIDs to human-readable names.
//
// OID-nya diambil dari pg_type dan sengaja ditulis lengkap: sebelumnya 700
// dikomentari "FLOAT8" padahal 700 itu FLOAT4 — FLOAT8 adalah 701. Akibatnya
// SETIAP kolom metric jatuh ke "text", karena nds() mengembalikan double
// precision (701) dan sum() atas kolom numeric mengembalikan numeric (1700).
// Terbukti di /execute terhadap DB client: cssr, num_cssr, denum_cssr, dan
// payload_mbyte semuanya dilaporkan bertipe "text".
func pgTypeToName(oid uint32) string {
	switch oid {
	case 1082, 1114, 1184: // DATE, TIMESTAMP, TIMESTAMPTZ
		return "date"
	case 20, 21, 23, 700, 701, 1700: // INT8, INT2, INT4, FLOAT4, FLOAT8, NUMERIC
		return "numeric"
	case 16: // BOOL
		return "boolean"
	default:
		return "text"
	}
}

// AuditLog menyimpan log query ke tabel ai_query_log.
type AuditLog struct {
	DB *pgx.Conn
}

// NewAuditLog creates a new AuditLog with DB connection.
func NewAuditLog(db *pgx.Conn) *AuditLog {
	return &AuditLog{DB: db}
}

// SaveFromDSN saves an audit log entry using a DSN connection string.
func SaveFromDSN(dsn string, entry LogEntry) error {
	conn, err := pgx.Connect(context.Background(), dsn)
	if err != nil {
		return fmt.Errorf("connect to database: %w", err)
	}
	defer conn.Close(context.Background())

	audit := &AuditLog{DB: conn}
	return audit.Save(context.Background(), entry)
}

// LogEntry adalah entri yang akan disimpan ke ai_query_log.
type LogEntry struct {
	TraceID       string            `json:"trace_id"`
	Question      string            `json:"question"`
	IntentJSON    string            `json:"intent_json"`
	SQL           string            `json:"sql"`
	DurationMS    int64             `json:"duration_ms"`
	RowCount      int               `json:"row_count"`
	Error         string            `json:"error,omitempty"`
	User          string            `json:"user"`
	Feedback      string            `json:"feedback,omitempty"`
	Clarification string            `json:"clarification_needed,omitempty"`
	Metadata      map[string]string `json:"metadata,omitempty"`
}

// Save menyimpan log query ke ai_query_log.
func (a *AuditLog) Save(ctx context.Context, entry LogEntry) error {
	// Kolomnya `user_name`, BUKAN `user`. `user` reserved keyword di Postgres —
	// versi sebelumnya gagal parse untuk SETIAP insert:
	//   ERROR: syntax error at or near "user" (SQLSTATE 42601)
	// Lihat deploy/initdb/02-audit-table.sql.
	query := `INSERT INTO ai_query_log
		(trace_id, question, intent_json, sql, duration_ms, row_count, error, user_name, feedback, clarification_needed, metadata, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, NOW())`

	metadataJSON := "{}"
	if len(entry.Metadata) > 0 {
		data, err := json.Marshal(entry.Metadata)
		if err == nil {
			metadataJSON = string(data)
		}
	}

	_, err := a.DB.Exec(ctx, query,
		entry.TraceID,
		entry.Question,
		entry.IntentJSON,
		entry.SQL,
		entry.DurationMS,
		entry.RowCount,
		entry.Error,
		entry.User,
		entry.Feedback,
		entry.Clarification,
		metadataJSON,
	)

	if err != nil {
		return fmt.Errorf("audit log save: %w", err)
	}

	log.Printf("[audit] logged query trace_id=%s duration=%dms rows=%d", entry.TraceID, entry.DurationMS, entry.RowCount)
	return nil
}

// IntentToJSON mengkonversi QueryIntent ke JSON string.
func IntentToJSON(intent planner.QueryIntent) (string, error) {
	data, err := json.Marshal(intent)
	if err != nil {
		return "", fmt.Errorf("marshal intent: %w", err)
	}
	return string(data), nil
}
