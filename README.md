# KPI SQL AI

AI offline yang mengubah pertanyaan bahasa manusia jadi query PostgreSQL atas
data KPI network telco. Jalan sepenuhnya on-prem, tanpa internet.

**Status: berjalan end-to-end.** Backend + frontend jalan, 65 metric di catalog
(2G/4G/5G), 8 tabel fakta (harian / per jam / busy hour), 32 kasus eval.

Gate M6 (intent exact match >= 90%) **belum lolos** — terukur 75-78% tergantung
model. Lima kasus gagal di keempat model yang diuji, semuanya soal memilih antara
dua metric yang sama-sama masuk akal. Detail dan angkanya di
[docs/QWEN_TASKS.md](docs/QWEN_TASKS.md).

## Baca ini dulu

| File | Isi |
|---|---|
| [PLAN.md](PLAN.md) | Arsitektur, milestone M0-M6, guardrails, definition of done |
| [docs/CONTRACTS.md](docs/CONTRACTS.md) | Skema catalog, tipe Go, QueryIntent, algoritma renderer, API |
| [docs/LLM_PROVIDERS.md](docs/LLM_PROVIDERS.md) | LM Studio (dev) vs vLLM (prod), hasil ukur, larangan keras |
| [docs/HANDOFF_PROMPT.md](docs/HANDOFF_PROMPT.md) | Prompt untuk sesi Claude baru |
| [docs/QWEN_TASKS.md](docs/QWEN_TASKS.md) | Task card model lokal + catatan keputusan, hasil ukur, perbandingan model |
| [docs/DEMO.md](docs/DEMO.md) | Skrip demo 10 menit ke client |
| [docs/FEEDBACK_CLIENTS.md](docs/FEEDBACK_CLIENTS.md) | Feedback mentah dari client, per tanggal |

## Ide intinya, satu paragraf

Text-to-SQL polos gagal di domain ini: ada ratusan kolom dengan nama mirip,
fungsi custom `nds()`, dan aturan agregasi yang halus (rasio harus naik level
lewat `sum(num)/sum(denum)`, tidak pernah lewat `avg(rasio)`). Jadi LLM-nya
tidak disuruh menulis SQL sama sekali. Dia cuma menghasilkan **`QueryIntent`**
— JSON terstruktur berisi metric, dimensi, grain, filter — dan SQL-nya
di-generate deterministik oleh Go template renderer dari **KPI catalog**.
Hasilnya: SQL selalu valid, nama kolom selalu benar, dan aturan roll-up
dijamin kode, bukan dijamin prompt.

```
NL → [retriever] → [LLM + guided JSON] → QueryIntent → [renderer] → SQL → [guard] → hasil
```

## Struktur

```
backend/
  catalog/            KPI catalog (YAML) — ini semantic layer-nya
    metrics/          65 metric (2G/4G/5G), disalin verbatim dari SQL client
    tables.yaml       8 tabel fakta: daily, hourly, busy hour
    dimensions.yaml   10 dimensi   filters.yaml  9 filter
    .embeddings/      cache embedding — DERIVED, jangan diedit tangan
  internal/
    catalog/          load + validate + index
    retriever/        hybrid keyword + embedding
    llm/              client OpenAI-compatible (LM Studio / vLLM), guided json
    planner/          NL -> QueryIntent
    renderer/         QueryIntent -> SQL  ← inti sistem
    guard/            parse, EXPLAIN, limit, read-only
    executor/         jalankan query, stream hasil
    audit/            log ke Postgres
    api/              http handlers + SSE
  cmd/                6 tool CLI — lihat bagian "Tools CLI"
  eval/gold.yaml      32 kasus eval
frontend/             Next.js 15 — chat UI + intent editor + SQL viewer
deploy/               docker-compose, role read-only
```

## Setup dev

```bash
cd backend && go mod tidy      # butuh internet sekali, lalu commit go.sum
cd ../deploy && docker compose up -d postgres

#command powershell windows
cd c:\Users\User\Documents\coding\kpi-sql-ai\backend
Get-Content .env | Where-Object { $_ -match '^\s*[A-Z]' } | ForEach-Object {
  $k,$v = $_ -split '=',2
  Set-Item "env:$($k.Trim())" $v.Trim()
}
go run ./cmd/server

```

**LM Studio** (jalan di host, bukan container):

1. Load model LLM. **`qwen/qwen3.5-9b` (6,6 GB) pilihan terbaik saat ini** —
   diukur 24/32 lawan 25/32 milik `qwen3.6-35b-a3b` (17,2 GB), tapi latency p95
   2278 ms lawan 6499 ms. Satu kasus tidak sepadan dengan 3x latency, dan margin
   itu yang melindungi gate p95 < 8 detik. Perbandingan empat model lengkap di
   [docs/QWEN_TASKS.md](docs/QWEN_TASKS.md).
2. Load model embedding `bge-m3` — LM Studio bisa memuat keduanya sekaligus.
   **Wajib**: tanpa ini retrieval turun ke keyword-only.
3. Nyalakan Local Server (port 1234)
4. `curl http://127.0.0.1:1234/v1/models` → salin `id`-nya ke `LLM_MODEL` dan
   `EMBED_MODEL`. Jangan tebak nama model.

Set `LLM_REASONING_EFFORT=none` untuk model reasoning seperti Qwen3.6. Terukur:
tanpa itu 28,6 detik dan 756 token reasoning; dengan itu 2,0 detik dan nol.
`chat_template_kwargs` dan `/no_think` TIDAK berpengaruh pada model itu.

Produksi nanti pindah ke vLLM. Keduanya OpenAI-compatible, migrasinya cuma env
var — detail di [docs/LLM_PROVIDERS.md](docs/LLM_PROVIDERS.md).

## Tools CLI

Semuanya dijalankan dari `backend/`. Konfigurasi lewat **env var**, bukan file —
`.env` TIDAK dibaca otomatis oleh Go, jadi harus di-load dulu (lihat Setup dev).

| Tool | Untuk apa | Menyentuh DB client? |
|---|---|---|
| [`cmd/server`](backend/cmd/server) | Backend API — ini yang dipakai frontend | ✅ baca (read-only) |
| [`cmd/evalrun`](backend/cmd/evalrun) | Ukur akurasi planner terhadap gold set | ❌ |
| [`cmd/dbprobe`](backend/cmd/dbprobe) | Intip skema/isi DB client, read-only | ✅ baca |
| [`cmd/m2verify`](backend/cmd/m2verify) | Bandingkan SQL kita vs SQL tulisan client, sel per sel | ✅ baca |
| [`cmd/catalogen`](backend/cmd/catalogen) | Bootstrap stub catalog dari script SQL | ❌ |
| [`cmd/aliasgen`](backend/cmd/aliasgen) | Generate alias metric lewat LLM | ❌ |

---

### `evalrun` — mengukur akurasi

Yang paling sering dipakai. Menjalankan tiap pertanyaan di `eval/gold.yaml`
lewat planner, lalu membandingkan intent hasil vs yang diharapkan.

```bash
go run ./cmd/evalrun                                   # semua 32 kasus
go run ./cmd/evalrun -case g004,g013                   # subset
go run ./cmd/evalrun -out eval/results-2026-08-05.json # simpan buat di-diff
go run ./cmd/evalrun -gold eval/gold.yaml              # gold file lain
```

Exit code **1 kalau gate M6 tidak lolos** (intent exact match < 90%). Itu normal
selama masih di bawah target — bukan tanda tool-nya error.

> **JEBAKAN — dua default yang berbeda.** `cmd/server` memakai
> `LLM_REASONING_EFFORT=none`, tapi `cmd/evalrun` default `""` (reasoning
> MENYALA). Menjalankan evalrun tanpa menyetel env var itu berarti mengukur
> konfigurasi yang BUKAN yang dipakai server: terukur 43 detik per kasus lawan
> ~4 detik. Angkanya sah, tapi bukan angka sistemmu.
>
> Selalu setel eksplisit sebelum eval:
> ```powershell
> $env:LLM_MODEL="qwen/qwen3.5-9b"; $env:LLM_REASONING_EFFORT="none"
> ```

Env var yang dibaca: `LLM_MODEL`, `LLM_BASE_URL`, `LLM_STRUCTURED_MODE`,
`LLM_REASONING_EFFORT`, `LLM_MAX_TOKENS`, `LLM_TIMEOUT_SEC`, `LLM_DISABLE_THINKING`,
`EMBED_BASE_URL`, `EMBED_MODEL`, `EMBED_CACHE_DIR`, `CATALOG_DIR`.

Butuh LM Studio menyala dengan model LLM **dan** `bge-m3` ter-load. Tidak
menyentuh DB client sama sekali — hanya planner.

---

### `dbprobe` — melihat DB client tanpa merusaknya

```bash
go run ./cmd/dbprobe                    # laporan skema, hak akses, ukuran
go run ./cmd/dbprobe -q "select ..."    # satu query read-only
go run ./cmd/dbprobe -timeout 30s -q "..."
```

Butuh `DATABASE_DSN`. **Kredensial HANYA dari env var — jangan pernah ditulis ke
file yang ter-commit.**

Pengaman yang sudah terpasang, jadi tool ini aman dipakai eksplorasi:
- Hanya menerima `SELECT` / `WITH` / `EXPLAIN` / `SHOW`; selain itu ditolak.
- Multi-statement (`;`) ditolak.
- `statement_timeout` di-set dari flag `-timeout` (default 60 detik).
- Laporan defaultnya cuma menyentuh katalog sistem (`pg_class`,
  `information_schema`), tidak ada scan tabel penuh.

Tetap ingat DB-nya **produksi client ~6 TB**: selalu filter tanggal dan pakai
`LIMIT` untuk query ad-hoc.

---

### `m2verify` — gate M2 (angka kita vs angka client)

```bash
go run ./cmd/m2verify                                   # 4G, default 2023-12-01..07, site AMB002
go run ./cmd/m2verify -from 2023-12-01 -to 2023-12-31 -site AMB003
go run ./cmd/m2verify -ref testdata/m2_ref_4g.sql       # query pembanding lain
```

Menjalankan DUA query ke DB yang sama — SQL hasil renderer dan SQL tulisan
tangan client — lalu membandingkan **tiap sel**. Satu angka beda di luar
toleransi floating-point = gate GAGAL.

**Hanya ada untuk 4G.** Client tidak mengirim query pembanding 2G/5G, dan
menulis sendiri pembandingnya membuat test ini melingkar — membandingkan SQL
kita dengan SQL kita sendiri membuktikan nol. Sama berlakunya untuk varian
hourly dan busy hour. Catat sebagai risiko terbuka ke client: angka 4G harian
terverifikasi sel-per-sel, sisanya tidak.

---

### `catalogen` — bootstrap catalog dari SQL

```bash
go run ./cmd/catalogen -in ../sample_query.sql -out catalog/metrics/generated.yaml
go run ./cmd/catalogen -in query.sql                    # ke stdout
go run ./cmd/catalogen -in query.sql -table meas_5g_daily
```

Outputnya **STUB, bukan catalog jadi**. `label` dan `aliases` masih kasar dan
wajib direview — kualitas alias yang menentukan kualitas retrieval.

---

### `aliasgen` — menambah alias metric lewat LLM

```bash
go run ./cmd/aliasgen -dry-run                          # lihat dulu, jangan tulis
go run ./cmd/aliasgen -catalog-dir catalog/metrics -model qwen/qwen3.5-9b
```

Menulis ke `aliases_generated` di YAML — **terpisah** dari `aliases` yang sudah
direview manusia. Retriever memakai keduanya, jadi hasil generate bisa
dipromosikan atau dihapus tanpa merusak yang sudah divalidasi.

**Selalu `-dry-run` dulu.** Loader menolak alias yang identik antar metric, jadi
alias terlalu umum akan menggagalkan startup — itu jaring pengaman, tapi lebih
enak ketahuan sebelum file ditulis.

---

### Kapan alias perlu ditambah — dan kapan TIDAK

Kalau sebuah metric tidak terdeteksi dari pertanyaan, cek dulu apakah ia
**muncul di kandidat retrieval**:

- **Tidak muncul** → alias memang kurang. Tambahkan di
  `catalog/metrics/*.yaml`, `catalog/dimensions.yaml`, atau
  `catalog/filters.yaml`.
- **Muncul tapi tidak dipilih model** → alias TIDAK menolong. Menambahnya cuma
  menggeser peringkat yang sudah benar dan bisa memperburuk.

`catalog/.embeddings/embeddings.json` adalah **cache, bukan sumber kebenaran** —
jangan diedit tangan. `text_index` di dalamnya tidak pernah dibaca ke memori
(dibangun ulang dari catalog tiap start), dan ada pemeriksaan kebasian dua arah
yang akan menolak seluruh cache kalau isinya tidak cocok dengan catalog.

Setelah mengubah alias: **cukup restart server.** Cache mendeteksi sendiri
teksnya berubah dan membangun ulang. Selama rebuild, retrieval jalan
keyword-only — degradasi ini disengaja dan tercatat di log.

---

## Menjalankan test

```bash
cd backend && go build ./... && go vet ./... && go test ./...
cd frontend && npx tsc --noEmit && npm run build
```

`go test ./...` TIDAK memanggil LLM dan TIDAK menyentuh DB client — aman
dijalankan kapan saja.

## 15 metric prioritas PoC (asal-usul, 4G)

Katalog sekarang 65 metric mencakup 2G/4G/5G. Tabel di bawah adalah 15 metric
awal yang jadi titik berangkat — dipertahankan karena inilah yang diverifikasi
sel-per-sel dengan query tulisan tangan client (gate M2).

| Kategori | Metric |
|---|---|
| Accessibility | `cssr`, `rrc_setup_sr`, `e_rab_setup_sr` |
| Retainability | `e_rab_drop_rate` |
| Mobility | `ifho_sr`, `csfb_sr` |
| Traffic | `payload_mbyte`, `dl_traffic_volume_mbyte`, `ul_traffic_volume_mbyte` |
| Utilization | `dl_prb_utilization` |
| Availability | `cell_availability` |
| Quality | `user_dl_throughput_kbps`, `average_cqi` |
| VoLTE | `call_drop_rate`, `traffic_erl` |

Semua ekspresi disalin verbatim dari script SQL asli client. Nama kolom **tidak
boleh** dirapikan — typo di skema sumber adalah nama kolom yang sah.

## Catatan untuk client

Waktu memetakan script asli ke catalog, ditemukan bug copy-paste:

```sql
nds(sum(dl_qpsk_modulation_scheme_usage_num),      -- dl_
    sum(ul_qpsk_modulation_scheme_usage_denum))    -- ul_
    as ul_qpsk_modulation_scheme_usage
```

Numerator DL, denominator UL. Catalog loader punya validasi khusus untuk
menandai ketidakcocokan prefix seperti ini. Ini contoh konkret kenapa formula
KPI perlu disimpan terpusat sekali, bukan di-copy-paste ke puluhan script.
