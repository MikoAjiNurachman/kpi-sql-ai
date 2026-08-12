-- Role read-only khusus AI. Guardrail #1 (PLAN.md §7).
-- Ini pertahanan terkuat di sistem: walaupun semua lapisan lain bocor,
-- role ini tidak bisa menulis apa pun.
--
-- Di lingkungan client, minta DBA yang menjalankan ini dan sesuaikan
-- nama schema-nya.

CREATE ROLE kpi_ai_ro WITH LOGIN PASSWORD 'CHANGEME';

-- Tidak boleh bikin objek di mana pun
REVOKE CREATE ON SCHEMA public FROM kpi_ai_ro;

-- Hanya SELECT, hanya di schema yang relevan
GRANT USAGE ON SCHEMA r11 TO kpi_ai_ro;
GRANT SELECT ON ALL TABLES IN SCHEMA r11 TO kpi_ai_ro;
ALTER DEFAULT PRIVILEGES IN SCHEMA r11 GRANT SELECT ON TABLES TO kpi_ai_ro;

GRANT USAGE ON SCHEMA public TO kpi_ai_ro;
GRANT SELECT ON public.network_cell TO kpi_ai_ro;

-- Fungsi nds() harus bisa dipanggil
-- GRANT EXECUTE ON FUNCTION nds(numeric, numeric) TO kpi_ai_ro;
-- ^ sesuaikan signature setelah dapat definisi fungsi dari client

-- Sabuk pengaman di level role
ALTER ROLE kpi_ai_ro SET statement_timeout = '60s';
ALTER ROLE kpi_ai_ro SET idle_in_transaction_session_timeout = '30s';
ALTER ROLE kpi_ai_ro SET default_transaction_read_only = on;
