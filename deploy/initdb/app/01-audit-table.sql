-- Tabel audit log untuk setiap query yang dibuat.
-- Guardrail #10 (PLAN.md §7): Audit log setiap request.
-- Bahan improve + bahan fine-tune nanti.

-- CATATAN KOLOM `user_name`:
-- Versi sebelumnya memakai nama kolom `user`. Itu RESERVED KEYWORD di Postgres,
-- jadi file ini tidak pernah bisa dieksekusi sama sekali — `CREATE TABLE (...
-- user TEXT ...)` langsung syntax error, begitu juga INSERT-nya:
--   ERROR: syntax error at or near "user" (SQLSTATE 42601)
-- Dinamai ulang, bukan dikutip jadi "user", supaya query ad-hoc ke tabel ini
-- tidak wajib memakai tanda kutip selamanya.
CREATE TABLE IF NOT EXISTS ai_query_log (
    id              BIGSERIAL PRIMARY KEY,
    trace_id        TEXT NOT NULL,
    question        TEXT NOT NULL,
    intent_json     JSONB NOT NULL,
    sql             TEXT NOT NULL,
    duration_ms     INTEGER NOT NULL DEFAULT 0,
    row_count       INTEGER NOT NULL DEFAULT 0,
    error           TEXT,
    user_name       TEXT,
    feedback        TEXT,
    clarification_needed TEXT,
    metadata        JSONB,
    created_at      TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()
);

-- Index untuk query cepat berdasarkan trace_id dan waktu.
CREATE INDEX IF NOT EXISTS idx_ai_query_log_trace ON ai_query_log(trace_id);
CREATE INDEX IF NOT EXISTS idx_ai_query_log_created ON ai_query_log(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_ai_query_log_user ON ai_query_log(user_name) WHERE user_name IS NOT NULL;

-- Grant akses read-only untuk role kpi_ai_ro (opsional, biasanya audit ditulis oleh app).
-- GRANT SELECT ON ai_query_log TO kpi_ai_ro;
GRANT USAGE, SELECT ON SEQUENCE ai_query_log_id_seq TO kpi_ai_ro;
