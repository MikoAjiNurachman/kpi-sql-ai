# PLAN — Offline AI SQL Generator untuk Network KPI

**Status:** M0-M5 selesai & terverifikasi jalan end-to-end ke LM Studio (2026-07-27). Tersisa M6.
**Target:** PoC yang bisa didemoin ke client dalam ~3-4 minggu (1 dev)

> **GATE M2 LOLOS (2026-07-28).** SQL hasil renderer dijalankan di database
> produksi client dan dicocokkan angka per angka dengan query tulisan tangan
> mereka: **63 baris x 19 kolom = 1197 sel, semua identik.** Reproduksi:
> `DATABASE_DSN='...' go run ./cmd/m2verify`.
>
> Temuan penting dari database asli:
> - Schema `r11` di script client TIDAK ADA. Tabel sebenarnya
>   `public.meas_4g_daily` (37 partisi bulanan, Citus + columnar).
> - **EXPLAIN cost gate tidak berguna di Citus** — lihat §7.
> - Bukti P3 pada data nyata: rollup avg-of-ratio membuat site sehat CSSR
>   99.95% terbaca 42.82% (selisih 57 poin persen). Lihat §8.
>
> Masalah terbuka lain ada di [docs/HANDOFF_PROMPT.md](docs/HANDOFF_PROMPT.md).
**Stack:** Go (backend) + Next.js (frontend) + Qwen3.6-35B-A3B (local, offline)

Dokumen ini ditulis supaya bisa dieksekusi langsung oleh dev/agent lain tanpa
perlu tanya-tanya lagi. Kontrak data lengkap ada di [docs/CONTRACTS.md](docs/CONTRACTS.md).

---

## 0. Konteks

Client punya database Postgres berisi KPI network (4G RAN + VoLTE). Query
dikerjakan manual pakai SQL panjang (~200 baris, ratusan kolom). Kolega yang gak
bisa SQL harus minta tolong ke satu orang setiap kali butuh:

- ganti level agregasi (cell → site → region, daily → weekly → monthly)
- tambah/kurangi KPI
- ganti filter tanggal / region / site

**Goal PoC:** self-service. User ngetik bahasa manusia → keluar SQL yang benar,
plus hasilnya kalau mau.

**Bukan goal PoC:** general-purpose text-to-SQL untuk seluruh database.

### Constraint

| Item | Nilai |
|---|---|
| Konektivitas | Offline / on-prem. Tidak ada API eksternal |
| User trial | 3-5 |
| User production | 30-50 (peak concurrent realistis 5-8) |
| Model | Qwen3-Coder-30B-A3B (MoE, ~3.3B aktif, Apache 2.0) — sudah dipunya |
| Bahasa user | Indonesia + Inggris campur, banyak singkatan telco |

---

## 1. Prinsip Arsitektur (NON-NEGOTIABLE)

Ini bagian yang menentukan project sukses atau gagal. Jangan dinegosiasi waktu eksekusi.

### P1 — LLM tidak boleh menulis SQL

LLM hanya menghasilkan **`QueryIntent` (JSON terstruktur)**. SQL di-generate
deterministik oleh Go template renderer dari KPI catalog.

```
NL → [LLM] → QueryIntent JSON → [Renderer, deterministik] → SQL
```

Konsekuensi: SQL yang keluar **selalu** syntactically valid dan **selalu** pakai
nama kolom yang benar. Yang bisa salah cuma "user maksudnya apa" — dan itu bisa
diperbaiki user dengan mengedit intent lewat UI.

### P2 — LLM tidak boleh mengarang nama metric

JSON schema untuk guided decoding **dibangun on-the-fly per request**, dengan
`enum` diisi hanya dari kandidat metric hasil retrieval. Model secara harfiah
tidak punya token path untuk menghasilkan metric ID yang tidak ada.

Ini teknik paling berpengaruh di seluruh sistem. Detail: CONTRACTS.md §3.

### P3 — Rasio naik level lewat num/denum, tidak pernah lewat AVG

```sql
-- BENAR  (weekly dari daily)
nds(sum(num_rrc_setup_sr), sum(denum_rrc_setup_sr))

-- SALAH — angkanya keluar, tapi ngawur. Tidak ada yang sadar.
avg(rrc_setup_sr)
```

Aturan ini di-encode di rollup engine (§5), bukan di prompt. Prompt bisa
diabaikan model; kode tidak bisa.

### P4 — SQL selalu ditunjukkan ke user sebelum dieksekusi

Engineer telco tidak akan percaya angka dari black box. SQL yang bisa
di-copy-paste dan diverifikasi manual adalah fitur utama, bukan debug view.

### P5 — Kalau tidak yakin, tanya. Jangan menebak.

Planner yang tidak bisa memetakan sebagian request **wajib** mengembalikan
`clarification_needed` dengan pertanyaan spesifik. Menebak diam-diam = angka
salah dipakai buat keputusan = project mati.

---

## 2. Tech Stack

| Layer | Pilihan | Alasan |
|---|---|---|
| Backend | **Go 1.23+**, `net/http` + `chi` | Sesuai keahlian, single binary, gampang deploy on-prem |
| DB driver | `github.com/jackc/pgx/v5` | Standar de-facto Postgres di Go |
| SQL template | `text/template` (stdlib) | Cukup, zero dependency |
| SQL parser (guard) | `github.com/pganalyze/pg_query_go/v5` | Parser Postgres asli. Butuh cgo — kalau ribet, fallback ke `EXPLAIN` saja (lihat §7) |
| Catalog | YAML (`gopkg.in/yaml.v3`) | Bisa di-review lewat PR oleh SME |
| Inference (dev) | **LM Studio** (OpenAI-compatible, port 1234) | Sudah dipakai user. Cukup untuk dev + trial |
| Inference (prod) | **vLLM** | Continuous batching, wajib untuk 30-50 user |
| Embedding | `bge-m3` — **dilayani LM Studio juga** saat dev | Multilingual, ngerti Bahasa Indonesia. Tidak perlu Ollama |
| Vector search | **In-memory brute-force cosine di Go** | Cuma ~200-500 KPI. pgvector overkill untuk PoC |
| Abstraksi provider | env var `LLM_STRUCTURED_MODE` | Pindah LM Studio → vLLM cukup ganti config. Lihat [docs/LLM_PROVIDERS.md](docs/LLM_PROVIDERS.md) |
| Frontend | **Next.js 15 (App Router) + TypeScript** | Sesuai keahlian |
| UI kit | shadcn/ui + Tailwind | Cepat, gak perlu CDN (penting: offline) |
| SQL viewer | CodeMirror 6 (`@uiw/react-codemirror` + lang-sql) | Ringan, bundle lokal |
| Tabel hasil | TanStack Table | |
| Audit log | Tabel Postgres `ai_query_log` | Bahan improve + bahan fine-tune nanti |

### Catatan model & VRAM — Qwen3-Coder-30B-A3B

| Kuantisasi | VRAM (bobot) | Muat di |
|---|---|---|
| BF16 | ~61 GB | 2× A6000 / H100 |
| FP8 | ~31 GB | 1× A6000 48GB / L40S |
| AWQ / GPTQ 4-bit | ~17-19 GB | 1× RTX 4090 24GB (context sedang) |
| GGUF Q4_K_M | ~18-19 GB | 1× RTX 4090 24GB (via llama.cpp/Ollama) |

Karena MoE (cuma ~3.3B parameter aktif per token), decode-nya kencang — cocok
banget buat 30-50 user. Untuk PoC, 4-bit di satu 4090 sudah lebih dari cukup.

Di LM Studio, model dijalankan sebagai **GGUF Q4_K_M (~18-19 GB)** — muat di
satu 4090 24GB.

> **Penting:** verifikasi sejak M0 bahwa endpoint inference mendukung
> **structured output**, khususnya penegakan `enum`. LM Studio & vLLM baru:
> `response_format` dengan `json_schema`. vLLM lama: `guided_json`. Ollama:
> `format`. Kalau `enum` tidak ditegakkan, seluruh desain P2 gugur — cari tahu
> ini di hari pertama, bukan di minggu ketiga.
> Checklist spike lengkap: [docs/LLM_PROVIDERS.md](docs/LLM_PROVIDERS.md).

### Jalur migrasi dev → produksi

Dikembangkan di LM Studio, dideploy ke vLLM. Keduanya OpenAI-compatible, dan
kalau vLLM di server client cukup baru, **keduanya pakai jalur kode yang persis
sama** (`response_format`). Migrasi = ganti `LLM_BASE_URL` + `LLM_MODEL`.

Batasnya adalah concurrency: LM Studio tidak melakukan continuous batching.
Cukup untuk dev dan trial (3-5 user), **tidak cukup** untuk 30-50 user.
Perlakukan sebagai pemicu migrasi yang sudah direncanakan — masukkan ke proposal
client sejak awal, jangan sampai muncul sebagai kejutan di tengah jalan.

---

## 3. Layout Repo

```
kpi-sql-ai/
├── PLAN.md
├── docs/
│   ├── CONTRACTS.md            # skema catalog, QueryIntent, rollup rules
│   └── DEMO.md                 # skrip demo ke client (dibuat di M6)
├── frontend/
│   ├── src/
│   │   ├── app/
│   │   │   ├── layout.tsx
│   │   │   ├── page.tsx
│   │   │   └── globals.css
│   │   ├── components/
│   │   │   ├── QuestionInput.tsx
│   │   │   ├── IntentEditor.tsx
│   │   │   ├── SqlViewer.tsx
│   │   │   ├── ResultsTable.tsx
│   │   │   └── ClarificationBox.tsx
│   │   └── lib/
│   │       ├── api.ts
│   │       ├── types.ts
│   │       └── utils.ts
│   ├── package.json
├── backend/
│   ├── cmd/
│   │   ├── server/main.go
│   │   ├── catalogen/main.go   # bootstrap catalog dari SQL lama
│   │   └── evalrun/main.go     # eval harness
│   ├── internal/
│   │   ├── catalog/            # load + validate YAML, index
│   │   ├── retriever/          # hybrid keyword + embedding
│   │   ├── llm/                # client vLLM/Ollama, guided json
│   │   ├── planner/            # NL -> QueryIntent
│   │   ├── renderer/           # QueryIntent -> SQL  <-- inti sistem
│   │   ├── guard/              # parse, EXPLAIN, limit, read-only
│   │   ├── executor/           # jalankan query, stream hasil
│   │   ├── audit/              # log ke Postgres
│   │   └── api/                # http handlers + SSE
│   ├── catalog/
│   │   ├── tables.yaml
│   │   ├── dimensions.yaml
│   │   ├── filters.yaml
│   │   └── metrics/
│   │       ├── accessibility.yaml
│   │       ├── retainability.yaml
│   │       ├── mobility.yaml
│   │       ├── traffic.yaml
│   │       ├── utilization.yaml
│   │       ├── quality.yaml
│   │       └── volte.yaml
│   ├── eval/
│   │   ├── gold.yaml           # 20 (PoC) -> 100 (prod) pertanyaan
│   │   └── golden_sql/         # snapshot SQL hasil renderer
│   └── go.mod
├── frontend/                   # Next.js
└── deploy/
    ├── docker-compose.yml
    └── vllm.env
```

---

## 4. Alur Request (end to end)

```
POST /api/v1/ask  { "question": "cssr sama payload per site region PUMA desember 2023, weekly" }
  │
  ├─ 1. Retriever      cari kandidat metric  → [cssr, payload_mbyte, dl_traffic_volume_mbyte, ...] (top 25)
  │                    cari kandidat dimension/filter
  │
  ├─ 2. Planner        bangun JSON Schema DINAMIS (enum = 25 kandidat tadi)
  │                    panggil LLM dengan guided_json
  │                    → QueryIntent
  │
  ├─ 3. Validator      cek intent vs catalog (metric ada? grain didukung tabel? dimensi valid?)
  │                    kalau ada yang gak jelas → return clarification_needed, STOP
  │
  ├─ 4. Renderer       QueryIntent → SQL  (deterministik, text/template)
  │
  ├─ 5. Guard          pg_query parse → cek cuma SELECT
  │                    EXPLAIN → tolak kalau cost > threshold
  │                    inject LIMIT + statement_timeout
  │
  ├─ 6. Response       { intent, sql, explain_summary, warnings[] }
  │                    ── user lihat & approve ──
  │
  └─ 7. POST /api/v1/execute  { intent }  → stream hasil (SSE) → tabel + export CSV
```

Perhatikan: **eksekusi adalah endpoint terpisah**. Generate SQL tidak pernah
langsung nge-hit database. Ini penting buat keamanan dan buat kepercayaan user.

---

## 5. Rollup Engine — Inti Sistem

Ini yang dijual. Semua metric punya `kind`, dan `kind` menentukan cara dia naik level.

| `kind` | SQL yang dihasilkan | Perilaku naik level |
|---|---|---|
| `counter` | `sum(col)` | Aman, jumlahin saja |
| `ratio` | `nds(<num_expr>, <den_expr>)` | **Recompute** dari num/denum. Tidak pernah avg |
| `gauge` | `avg(col)` / `max(col)` / `min(col)` | Avg biasa, atau weighted kalau ada `weight` |
| `derived` | ekspresi atas metric lain | Dihitung setelah agregasi |

Untuk `ratio`, numerator dan denominator masing-masing punya `op` (`sum` atau
`product`) di atas daftar kolom. Ini meng-cover semua pola di script asli:

```yaml
# rasio biasa
numerator:   { op: sum, terms: [num_rrc_setup_sr] }
denominator: { op: sum, terms: [denum_rrc_setup_sr] }
# -> nds(sum(num_rrc_setup_sr), sum(denum_rrc_setup_sr))

# rasio produk (CSSR)
numerator:   { op: product, terms: [num_rrc_setup_sr, num_e_rab_setup_sr, s1_signal_connection_est_sr_num] }
denominator: { op: product, terms: [denum_rrc_setup_sr, denum_e_rab_setup_sr, s1_signal_connection_est_sr_denum] }
# -> nds(sum(a)*sum(b)*sum(c), sum(x)*sum(y)*sum(z))

# rasio jumlah (E-RAB QCI1+QCI5)
numerator:   { op: sum, terms: [e_rab_setup_volte_qci1_num, e_rab_setup_volte_qci5_num] }
# -> nds(sum(q1)+sum(q5), ...)

# denominator gabungan (paging congestion)
denominator: { op: sum, terms: [number_of_paging_records_received_by_the_enodeb_unit,
                                number_of_paging_records_congested_at_the_enodeb_unit] }
```

**Kenapa naik level jadi otomatis benar:** karena `ratio` selalu di-render ulang
dari kolom mentah, mengubah level agregasi cuma berarti membuang kolom dari
`GROUP BY`. Ekspresi metric-nya tidak berubah sama sekali. Cell → site → region
→ national semuanya benar tanpa kode tambahan.

Detail lengkap skema: CONTRACTS.md §1-2.

---

## 6. Milestones

Urutannya sengaja: **renderer selesai dan teruji sebelum LLM masuk.** Kalau
mulai dari LLM, kamu debugging dua sumber ketidakpastian sekaligus dan tidak akan
pernah tahu yang salah yang mana.

---

### M0 — Bootstrap & de-risk (1 hari)

- [ ] `go mod init`, layout folder, `chi` router, `GET /healthz`
- [ ] `docker-compose.yml`: Postgres (dev). LM Studio jalan di host, bukan container
- [ ] Client LLM di `internal/llm` — satu implementasi, switch `StructuredMode`
      (kontrak sudah ada di `internal/llm/provider.go`)
- [ ] **Spike kritikal:** jalankan seluruh checklist di
      [docs/LLM_PROVIDERS.md](docs/LLM_PROVIDERS.md) terhadap LM Studio.
      Yang paling menentukan: `enum` ditegakkan 20× berturut-turut, termasuk
      enum panjang 25 item.
- [ ] Ukur p50/p95 dengan 5 request bersamaan → baseline argumen kapan vLLM perlu

**Gate:** kalau `enum` tidak ditegakkan, STOP dan lapor. Rencana cadangan ada di
LLM_PROVIDERS.md — dan kalau berakhir di `ModePromptOnly`, itu **risiko terbuka
yang harus dicatat ke client**, bukan sesuatu yang dianggap setara.

---

### M1 — Catalog + generator (3 hari)

- [ ] Definisikan tipe Go untuk catalog (CONTRACTS.md §1)
- [ ] Loader + validator: ID unik, kolom tidak kosong, `kind` valid,
      referensi tabel ada, tidak ada alias duplikat antar metric
- [ ] **`cmd/catalogen`** — one-shot tool: baca file SQL lama, ekstrak pola
      - `nds(sum(A), sum(B)) as C`                      → `kind: ratio`
      - `nds(sum(A)*sum(B), sum(X)*sum(Y)) as C`        → `kind: ratio, op: product`
      - `nds(sum(A)+sum(B), sum(X)+sum(Y)) as C`        → `kind: ratio, op: sum`
      - `sum(A) as B`                                   → `kind: counter`
      - `avg(A) as B`                                   → `kind: gauge`

      Output: stub YAML per kategori. Dari script contoh client harusnya keluar
      **~80 metric** langsung. Ini menghemat 1-2 minggu kerja manual.
- [ ] Review manual + isi `label` & `aliases` untuk **15 metric prioritas**
      (sisanya menyusul di fase produksi)
- [ ] `tables.yaml`, `dimensions.yaml`, `filters.yaml` (isi dari script asli)

**15 metric prioritas PoC:** `cssr`, `rrc_setup_sr`, `e_rab_setup_sr`,
`e_rab_drop_rate`, `ifho_sr`, `csfb_sr`, `payload_mbyte`,
`dl_traffic_volume_mbyte`, `ul_traffic_volume_mbyte`, `dl_prb_utilization`,
`cell_availability`, `user_dl_throughput_kbps`, `average_cqi`, `call_drop_rate`,
`traffic_erl`.

> **Temuan waktu review script asli — sekalian jadi bahan jualan:**
> ```sql
> nds(sum(dl_qpsk_modulation_scheme_usage_num),      -- <-- dl_
>     sum(ul_qpsk_modulation_scheme_usage_denum))    -- <-- ul_
>     as ul_qpsk_modulation_scheme_usage
> ```
> Numerator DL, denominator UL. Bug copy-paste. `catalogen` harus **flag**
> ketidakcocokan prefix `dl_`/`ul_` antara numerator, denominator, dan alias
> sebagai warning — bukan diam-diam ikut menyalin bug-nya.
> Kasus ini adalah argumen terkuat ke client kenapa formula harus tersentralisasi.

**Gate:** catalog ter-load, tervalidasi, 15 metric prioritas lengkap dengan alias.

---

### M2 — Renderer (4 hari) ← **milestone terpenting**

**Belum ada LLM sama sekali di fase ini.** Input berupa `QueryIntent` yang ditulis tangan.

- [ ] `renderer.Render(intent QueryIntent, cat *Catalog) (string, error)`
- [ ] Bangun SELECT: kolom periode → dimensi → ekspresi metric
- [ ] Time grain: `day` → `m.date`; `week`/`month` → `date_trunc('week', m.date)::date as period`
- [ ] Auto-join: kumpulkan join yang dibutuhkan dari dimensi & filter, dedup, urutkan stabil
- [ ] WHERE: rentang tanggal (wajib) + filter dari catalog (parameterized, `$1`, `$2`, ...)
- [ ] GROUP BY: turunkan otomatis dari kolom non-agregat. Jangan minta LLM menentukan ini
- [ ] ORDER BY, LIMIT
- [ ] `expose_parts`: ikut emit `sum(num) as num_x, sum(den) as denum_x`
- [ ] Output di-format rapi — gaya leading-comma seperti script aslinya, supaya
      terasa familiar buat user
- [ ] **Golden tests**: 15 intent → 15 file `.sql` di `eval/golden_sql/`.
      Setiap perubahan renderer harus lolos diff
- [ ] **Test paling penting:** intent yang sama, `time_grain` day vs week vs
      month, dan `dimensions` cell vs site vs region → assert ekspresi metric
      **identik**, cuma GROUP BY yang berubah

**Gate:** semua golden test hijau. Satu SQL hasil renderer dijalankan di DB asli
dan hasilnya **dicocokkan angka per angka** dengan output script manual client.

---

### M3 — Guardrails & executor (2 hari) ✅ DONE

- [x] Role Postgres read-only khusus AI, di-grant hanya ke schema yang perlu
      → `deploy/initdb/01-readonly-role.sql`
- [x] `guard.Validate(sql)`:
      - regex-based parser, tolak kalau keyword pertama bukan SELECT
      - tolak multi-statement (`;`)
      - deteksi dangerous keywords (DROP, DELETE, UPDATE, INSERT, ALTER, CREATE, TRUNCATE, EXEC)
      - fallback ke regex saat pg_query_go (cgo) tidak tersedia
- [x] `EXPLAIN (FORMAT JSON)` sebelum eksekusi → tolak kalau `Total Cost` > threshold 5e7
      → `executor.explain()` + `guard.CheckCost()`
- [x] `SET LOCAL statement_timeout = '60s'` via role Postgres (`ALTER ROLE kpi_ai_ro SET statement_timeout`) + context timeout 65s di Go
- [x] `LIMIT` otomatis (default 5000) kalau intent tidak menyebutkan
      → `guard.InjectSafety()`
- [x] Batas rentang tanggal: max 92 hari untuk grain `day`
      → `guard.ValidateDateRange()` — hard error, bukan warning
- [x] Executor streaming + export CSV
      → `executor.Run()` (channel), `executor.RunWithSSE()` (Server-Sent Events),
        `executor.ExportCSV()` (file download)
- [x] Tabel `ai_query_log`: `question, intent_json, sql, duration_ms, row_count, error, user, feedback`
      → `deploy/initdb/02-audit-table.sql` + `executor.AuditLog.Save()`

**Gate:** ✅ upaya injeksi (`; drop table`, `DELETE FROM`, `UPDATE SET`, `INSERT INTO`,
  `ALTER TABLE`, `CREATE TABLE`, `TRUNCATE`, `EXEC`) semuanya ditolak.
  11/11 test injection passed.

---

### M4 — Retriever + Planner (4 hari) ✅ DONE

- [x] **Alias expansion (sekali jalan, offline):** tool `cmd/aliasgen` untuk generate
      5-8 alias per metric via LLM. Output disimpan ke `aliases_generated` di YAML,
      terpisah dari `aliases` yang divalidasi SME.
      → `backend/cmd/aliasgen/main.go`
- [x] Embed setiap metric: `label + aliases + deskripsi` → bge-m3, cache ke disk
      → `retriever.BuildEmbeddingsWithClient()` + `saveCache()` / `loadCache()`
      → JSON cache di `catalog/.embeddings/embeddings.json`
- [x] Hybrid retrieval: skor keyword (token overlap) + cosine similarity,
      normalisasi, gabung. Ambil top-25 metric, top-10 dimensi/filter
      → `retriever.Retrieve()` — hybrid score = keyword*60% + embedding*40%
      → cross-method match di-boost 1.3x
- [x] **Dynamic JSON Schema builder** — enum `metrics` diisi persis ID kandidat
      hasil retrieval (CONTRACTS.md §3). Ini yang mencegah halusinasi
      → `planner.BuildSchema()` (sudah ada, tidak berubah)
- [x] Prompt: system prompt ringkas + few-shot 8 contoh (pertanyaan → intent)
      → `planner.buildSystemPrompt()` — include TODAY, full examples dengan
        date token (@last_week_start, @today-90d, @month_start)
- [x] Parsing tanggal relatif: "minggu lalu", "bulan kemarin", "3 bulan terakhir",
      "Desember 2023". **Selesaikan di Go, bukan di LLM** — LLM buruk
      soal aritmetika tanggal.
      → `planner.resolveDates()` + `resolveToken()`
      → Support: @today, @today-Nd, @last_week_start, @month_start
- [x] Jalur `clarification_needed` (P5)
      → Planner return clarification_needed jika 0 metric matched
- [x] Retry 1× kalau validasi intent gagal, dengan pesan error validator disuntikkan balik
      → retry logic di `planner.Plan()`

**Gate:** TODO — perlu setup LLM + DB untuk eval penuh. Skeleton siap.

> **Catatan:** Embedding generation memerlukan LLM yang reachable (bge-m3 via
> endpoint embedding). Saat dev, cache akan kosong dan retriever berjalan
> mode keyword-only. Setelah generate sekali, cache tersimpan di disk.

---

### M5 — Frontend Next.js (4 hari) ✅ DONE

Satu halaman, tiga panel:

```
┌──────────────────────────────────────────────────────────┐
│  [ input pertanyaan ]                          [ Kirim ] │
├────────────────────────┬─────────────────────────────────┤
│  INTENT (editable)     │  SQL (read-only, syntax hl)     │
│                        │                                 │
│  Metrics   [chip] [+]  │  select                         │
│  Group by  [chip] [+]  │    date_trunc('week', m.date)…  │
│  Periode   [ ▾ week ]  │  …                              │
│  Tanggal   [__] [__]   │                    [ Copy SQL ] │
│  Filter    region=PUMA │                                 │
│                        │                                 │
│  → ubah apa pun di sini, SQL re-render instan            │
├────────────────────────┴─────────────────────────────────┤
│  [ Jalankan Query ]     hasil → tabel + [Export CSV]      │
└──────────────────────────────────────────────────────────┘
```

- [x] Streaming respons planner via SSE — `askQuestion()` di `src/lib/api.ts`
- [x] **Intent editor** — fitur pembeda. Chip metrics/dimensions, dropdown,
      date picker, filter builder. Setiap edit memanggil
      `POST /api/v1/render` (deterministik, tanpa LLM, <5 ms)
- [x] Panel SQL: read-only dengan syntax highlighting + tombol copy
- [x] Tabel hasil: sticky header, format angka lokal (id-ID), auto-detect numeric columns
- [x] Tombol feedback 👍/👎 → masuk `POST /api/v1/feedback`
- [x] State `clarification_needed` ditampilkan sebagai ClarificationBox,
      bukan error — dengan list metric suggestions
- [x] **Semua asset di-bundle lokal** (lucide-react icons). Tidak ada request CDN.
- [x] Export CSV via `POST /api/v1/execute?format=csv`

**Gate:** ✅ dari ketik pertanyaan sampai hasil tabel, tanpa buka terminal.

> **Catatan implementasi:**
> - Next.js 14 + React 18 + TypeScript + Tailwind CSS
> - Build ~95KB total JS (gzip), sangat ringan
> - Semua komponen: `QuestionInput`, `IntentEditor`, `SqlViewer`, `ResultsTable`, `ClarificationBox`
> - API client terstruktur di `src/lib/api.ts` — 1 fungsi per endpoint backend

---

### M6 — Eval harness + demo (SEBAGIAN — harness rusak)

- [x] `eval/gold.yaml` — 20 pertanyaan + expected intent
- [x] `docs/DEMO.md` — skrip demo 10 menit (perlu koreksi: nama model & peringatan latency)
- [~] `cmd/evalrun` — ADA tapi **belum pernah menghasilkan angka yang sah**.
      Enam cacat, semuanya terbukti lewat eksekusi:

      1. Default `CATALOG_DIR=../catalog` salah -> invocation default langsung mati
      2. **Metric tidak ikut menentukan pass/fail** -> harness buta ke kesalahan
         pemilihan KPI, yaitu justru failure mode yang paling ingin diukur
      3. `pct /= n * 100.0` -> semua persentase meleset 100x
      4. `context_of` rekursif tanpa memo -> rantai g001..g004 = 10 panggilan LLM
      5. `EmbedModel` tidak diset -> eval jalan keyword-only, beda dari server
      6. `order_by` & `limit` di-parse tapi tidak pernah dibandingkan

- [ ] Baseline eval yang jujur — BELUM ADA. Tidak ada satu pun file hasil di disk.

**Gate PoC:** lihat §8. Belum bisa dinilai sampai harness diperbaiki.

---

## 6b. Status per 2026-07-28

| Milestone | Status |
|---|---|
| M0 spike | Selesai — structured output terbukti, enum ditegakkan |
| M1 catalog | Selesai — 15 metric + `cmd/catalogen` (65 metric terekstrak dari SQL client) |
| M2 renderer | **GATE LOLOS** — 1197 sel identik dengan tulisan tangan client di DB produksi |
| M3 guard/executor | Selesai, dengan catatan cost gate tidak efektif di Citus (§7) |
| M4 planner/retriever | Selesai — refinement 3 langkah terbukti jalan |
| M5 frontend | Selesai — belum diuji end-to-end dengan DB nyata |
| M6 eval | **Harness rusak, belum ada baseline** |

### Masalah terbuka

1. **Akurasi pemilihan metric belum diukur.** Sampel manual menunjukkan
   kesalahan nyata ("traffic dl sama ul" -> `traffic_erl`; "drop rate" ->
   `dl_prb_utilization`). Ini yang harus diangkakan M6.
2. **P5 dilanggar model.** Pertanyaan ambigu ditebak, bukan ditanyakan.
   Perbaikannya gate ambiguitas deterministik di Go — keputusan desain,
   perlu persetujuan pemilik produk dulu.
3. **Planner menghasilkan metric duplikat** (`[traffic_erl traffic_erl]`).
   `ValidateIntent` tidak menolaknya.
4. **Latency 50-100 detik** vs gate p95 < 8 detik. Reasoning sengaja aktif
   (keputusan user). Gate harus dinegosiasi ulang dengan client.
5. **`/execute` belum diuji end-to-end.** DB sudah tersedia; masih perlu role
   read-only khusus AI dari client.
6. **DEMO.md perlu koreksi** — menyebut model yang tidak ter-load, dan tidak
   memperingatkan bahwa tiap pertanyaan makan ~60-100 detik.

---

## 7. Guardrails — Checklist

| # | Kontrol | Milestone |
|---|---|---|
| 1 | Role Postgres read-only, grant terbatas per schema | M3 |
| 2 | Parse SQL, tolak node non-SELECT | M3 |
| 3 | Tolak multi-statement | M3 |
| 4 | `EXPLAIN` cost gate sebelum eksekusi | M3 |
| 5 | `statement_timeout` 60s | M3 |
| 6 | `LIMIT` otomatis | M3 |
| 7 | Batas rentang tanggal per grain | M3 |
| 8 | Semua filter parameterized (`$1`), tidak pernah string concat | M2 |
| 9 | Generate dan execute adalah endpoint terpisah | M2/M3 |
| 10 | Audit log setiap request | M3 |
| 11 | Rate limit per user | M5 |

> Catatan soal SQL injection: karena SQL dibangun dari template + catalog, dan
> **nilai** filter selalu jadi parameter query, permukaan serangannya sangat
> kecil sejak desain. Guard di atas adalah pertahanan berlapis, bukan pertahanan
> utama. Yang tetap wajib: **jangan pernah** meng-interpolasi nilai dari intent
> ke string SQL secara langsung — hanya *identifier* dari catalog (yang sudah
> divalidasi terhadap allowlist) yang boleh masuk template.

---

## 8. Definition of Done — PoC

PoC dianggap selesai kalau **semua** ini terpenuhi:

1. 20 pertanyaan gold → **≥90% intent benar**
2. **100% SQL yang dihasilkan valid** dan jalan (dijamin renderer, bukan LLM)
3. Skenario naik level terbukti: satu pertanyaan, lalu ganti grain
   day→week→month dan level cell→site→region; angka dicocokkan dengan
   perhitungan manual expert dan **sama persis**
4. Latency p95 < 8 detik untuk generate SQL
5. 5 request bersamaan tetap lancar
6. Berjalan sepenuhnya offline — cabut kabel jaringan waktu demo, tetap jalan
7. Percobaan injeksi ditolak
8. Satu orang non-SQL dari tim client berhasil pakai tanpa dituntun

### Skrip demo (5 pertanyaan)

| # | Pertanyaan | Yang dibuktikan |
|---|---|---|
| 1 | "CSSR sama payload per site di region PUMA, Desember 2023" | Alur dasar |
| 2 | "sama tapi weekly" | Rollup rasio benar ← **inti jualan** |
| 3 | "naikin ke level region" | Ganti level ← **pain point #1** |
| 4 | "tambahin drop rate, urutin CSSR terburuk, top 20" | Order/limit, refinement |
| 5 | "site mana yang CSSR-nya di bawah 95%?" | HAVING — kalau di luar scope, harus **menolak dengan sopan dan jelas**, bukan mengarang |

Pertanyaan #5 sengaja ada. Menunjukkan sistem tahu batas kemampuannya sendiri
lebih meyakinkan buat client teknis daripada 5 jawaban benar.

---

## 9. Risiko & Mitigasi

| Risiko | Dampak | Mitigasi |
|---|---|---|
| Structured output tidak reliable | Fatal, desain berubah | Spike di M0 (hari pertama), sebelum apa pun dibangun |
| Alias tidak cocok dengan istilah lapangan | Retrieval meleset, user frustrasi | Panen istilah dari chat/email request lama; feedback 👎 → tiket alias |
| Client minta scope melebar ke semua tabel | Timeline meledak | PoC dikunci ke `meas_4g_daily` + 15 metric. Tulis di kontrak |
| Metric lintas tabel fakta | Butuh CTE + full join | **Di luar scope PoC.** Tolak dengan pesan jelas |
| SME client tidak punya waktu review catalog | M1 mandek | Jadwalkan slot review sejak awal. Ini dependency, bukan opsional |
| GPU dipakai bareng workload lain | Latency tidak terduga | Minta GPU dedicated untuk trial |
| Data lebih besar dari dugaan | Query timeout | Ukur di M0. Kalau perlu: materialized view per level (fase produksi) |

---

## 10. Di Luar Scope PoC (jual sebagai fase 2)

- Query lintas tabel fakta (4G + 3G + 5G + transport)
- Grain `hour` (butuh tabel hourly)
- `HAVING` / filter berbasis threshold KPI
- Multi-turn conversation dengan memory
- Chart / visualisasi
- Scheduled report + email
- SSO / LDAP
- Fine-tuning model dari audit log
- Materialized view otomatis
- Deteksi anomali & insight naratif

---

## 11. Estimasi

| | PoC | Produksi penuh |
|---|---|---|
| Durasi | 3-4 minggu (1 dev) | 3-4 bulan (1-2 dev) |
| Metric ter-cover | 15 | 200+ |
| Gold eval | 20 pertanyaan | 100 pertanyaan |
| Hardware | 1× RTX 4090 24GB | 4090 kemungkinan masih cukup; ukur dulu sebelum beli A6000 |
| User | 3-5 | 30-50 |

> Rekomendasi negosiasi: **jangan biarkan client beli A6000/L40S di depan.**
> Qwen3-Coder-30B-A3B itu MoE dengan ~3.3B parameter aktif — di 4-bit dia muat
> dan kencang di satu 4090. Buktikan dulu di trial; upgrade hardware jadi
> keputusan berbasis data, bukan tebakan. Ini juga bikin proposal lo lebih
> kredibel daripada vendor yang langsung jual server mahal.

---

## 12. Langkah Pertama Buat Eksekutor

Kerjakan berurutan, jangan lompat:

1. **M0 spike dulu** — buktikan structured output reliable. Sebelum ini terbukti,
   jangan tulis kode lain.
2. Minta ke client: file SQL lengkap (bukan cuma sample), `\d+ r11.meas_4g_daily`,
   `\d+ network_cell`, definisi fungsi `nds()`, dan estimasi row count.
3. Jalankan `catalogen` atas SQL itu → review hasilnya bareng SME.
4. M2 sampai golden test hijau. **Baru** sentuh LLM.
