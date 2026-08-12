# Graph Report - .  (2026-08-03)

## Corpus Check
- 117 files · ~144,631 words
- Verdict: corpus is large enough that graph structure adds value.

## Summary
- 1054 nodes · 2157 edges · 67 communities (54 shown, 13 thin omitted)
- Extraction: 83% EXTRACTED · 17% INFERRED · 1% AMBIGUOUS · INFERRED: 357 edges (avg confidence: 0.82)
- Token cost: 461,323 input · 0 output

## Community Hubs (Navigation)
- Catalog Loader & Alias Generator
- Planner Unit Tests
- 2G KPI Definitions
- Frontend Chat UI
- Dimension & Filter Catalog
- LLM Client Test Doubles
- Eval Harness Scoring
- Retriever Cache & Scoring Tests
- HTTP API Router
- Query Executor & Audit Log
- Cross-Technology Render Tests
- Frontend Dependencies
- TypeScript Config
- Catalog Bootstrap Generator
- Demo Screenshot Analysis
- Catalog Schema Contract
- Streaming API & Tech Gate
- Demo Script & Eval Decisions
- API & Intent Contract
- Client Feedback Fixes
- SQL Guard & Golden Tests
- Catalog Validation Rules
- Renderer & M2 Verification
- SQL Literal Display
- M2 Number Verification Tool
- Dual Database Separation
- Database Probe Tool
- Multi-Tech Union & Error Codes
- Anti-Hallucination Principles
- QueryIntent Types
- Project Documentation Set
- Feedback & App DB Tasks
- Inference Provider Matrix
- UI Design Decisions
- Render Endpoint & Caching Bugs
- Client Database Reality
- Model & Embedding Stack
- PoC Scope & Definition of Done
- Audit Log Schema
- Next.js Config
- Next.js Type Shim
- Tailwind Config
- Latency Finding 51-75s
- M0 Structured Output Spike
- Model Name Discipline
- Bug: executeIntent Broken
- Eval Expect Inheritance
- Clarification UI Component
- Offline Asset Bundling
- SQL Viewer Component
- Backend Module Root

## God Nodes (most connected - your core abstractions)
1. `Join` - 48 edges
2. `Render()` - 34 edges
3. `loadCatalog()` - 33 edges
4. `NewRouterFull()` - 25 edges
5. `Load()` - 24 edges
6. `meas_5g_daily (5G fact table)` - 23 edges
7. `network_cell join (m.network_cell_id = n.id)` - 22 edges
8. `scoreCase()` - 21 edges
9. `Retriever` - 21 edges
10. `Dimension: site (n.site_id, level 2)` - 21 edges

## Surprising Connections (you probably didn't know these)
- `Verified client database facts` --references--> `meas_4g_daily (LTE daily KPI fact table)`  [INFERRED]
  docs/SESSION_2026-07-29.md → backend/catalog/tables.yaml
- `App DB vs client KPI DB separation` --semantically_similar_to--> `Postgres read-only AI role (kpi_ai_ro)`  [INFERRED] [semantically similar]
  deploy/docker-compose.yml → PLAN.md
- `Intent editor as demo wait-time filler` --references--> `Intent Editor (frontend differentiator)`  [EXTRACTED]
  docs/DEMO.md → PLAN.md
- `Deterministic retriever recall test (no LLM)` --references--> `Hybrid Retriever (keyword + embedding)`  [EXTRACTED]
  docs/SESSION_2026-07-29.md → PLAN.md
- `Bug 2.1 — max_tokens 2048 truncated reasoning, empty content` --references--> `cmd/evalrun (eval harness)`  [EXTRACTED]
  docs/SESSION_2026-07-29.md → PLAN.md

## Import Cycles
- None detected.

## Hyperedges (group relationships)
- **P5 deterministic ambiguity gate (absolute threshold + prior guard + threshold-clause detector)** — docs_session_2026_07_29_p5_ambiguity_gate, docs_session_2026_07_29_absolute_score_threshold, docs_session_2026_07_29_prior_nil_guard, docs_session_2026_07_29_detect_threshold_clause, backend_eval_gold_g005, backend_eval_gold_g018 [EXTRACTED 1.00]
- **Honest eval harness rebuild — from six defects to a legitimate 8/20 baseline** — plan_evalrun, docs_session_2026_07_29_metric_exact_set_match, docs_session_2026_07_29_expect_inherited_from_gold, docs_session_2026_07_29_context_of_memoization, docs_session_2026_07_29_average_denominator_expect_only, docs_session_2026_07_29_baseline_eval_8_of_20 [EXTRACTED 1.00]
- **SSE execution path — four independent breakages between DB and rendered table** — plan_executor, docs_session_2026_07_29_numeric_oid_mislabel, docs_session_2026_07_29_execute_intent_sse_mismatch, docs_session_2026_07_29_next_proxy_timeout, docs_session_2026_07_29_percent_at_display_layer [INFERRED 0.95]
- **Per-technology fact table family (2G/4G/5G sharing one skeleton and one join)** — backend_catalog_tables_meas_2g_daily, backend_catalog_tables_meas_4g_daily, backend_catalog_tables_meas_5g_daily, backend_catalog_joins_network_cell, backend_catalog_tables_cross_technology_union [EXTRACTED 1.00]
- **All catalog dimensions reachable through the network_cell join** — backend_catalog_joins_network_cell, backend_catalog_dimensions_cell, backend_catalog_dimensions_cell_name, backend_catalog_dimensions_site, backend_catalog_dimensions_site_name, backend_catalog_dimensions_managedelement_name, backend_catalog_dimensions_region, backend_catalog_dimensions_subnetwork_name, backend_catalog_dimensions_band, backend_catalog_dimensions_sector, backend_catalog_dimensions_vendor [EXTRACTED 1.00]
- **Multi-technology gold cases (g021-g026) testing technology selection** — backend_eval_gold_g021, backend_eval_gold_g022, backend_eval_gold_g023, backend_eval_gold_g024, backend_eval_gold_g025, backend_eval_gold_g026 [EXTRACTED 1.00]
- **End-to-end /api/v1/ask request flow** — plan_retriever, plan_planner, plan_queryintent, plan_renderer, plan_guard, plan_executor [EXTRACTED 1.00]
- **Constraint-in-code anti-hallucination strategy** — plan_p1_llm_no_sql, plan_p2_no_metric_hallucination, plan_p3_ratio_rollup, plan_p5_ask_dont_guess, plan_dynamic_json_schema [INFERRED 0.85]
- **Two-database topology (app DB writes, client KPI DB read-only)** — deploy_docker_compose_postgres_app, deploy_docker_compose_db_separation, deploy_initdb_app_readme_app_database_scripts, deploy_initdb_client_readme_client_database_scripts, plan_read_only_role [INFERRED 0.85]
- **Metric disambiguation flow: ambiguous NL query -> clarification -> quick picks or manual metric picker -> apply** — docs_image_user_nl_query_payload_availability_rrc, docs_image_metric_disambiguation_prompt, docs_image_quick_pick_metric_chips, docs_image_metric_picker_panel, docs_image_followup_refinement_input [EXTRACTED 1.00]
- **Per-RAT daily fact table family driving the single-technology query constraint** — docs_image_meas_2g_daily, docs_image_meas_4g_daily, docs_image_meas_5g_daily, docs_image_per_technology_fact_table_pattern, docs_image_payload_metric_naming_variants [EXTRACTED 1.00]
- **KPI catalog taxonomy (55 metrics grouped into accessibility, availability, mobility)** — docs_image_metric_category_accessibility, docs_image_metric_category_availability, docs_image_metric_category_mobility, docs_image_metric_picker_panel [EXTRACTED 1.00]
- **Pipeline query lintas teknologi (family → UNION ALL → validasi satuan)** — docs_contracts_metric_family, docs_contracts_union_renderer, docs_contracts_expose_parts, docs_contracts_catalog_load, docs_session_2026_08_01_union_all, docs_session_2026_08_01_family_expansion [EXTRACTED 1.00]
- **Pemisahan DB client (read-only) vs DB aplikasi (baca-tulis)** — docs_handoff_prompt_dua_database, docs_qwen_tasks_t8, docs_qwen_tasks_t9, docs_qwen_tasks_t10, docs_qwen_tasks_t11, docs_session_2026_07_30_testaskneverexecutes [EXTRACTED 1.00]
- **Loop pengukuran akurasi: gold set → evalrun → diagnosis retrieval vs model** — docs_contracts_gold_yaml, docs_contracts_evalrun, docs_handoff_prompt_baseline_8_20, docs_session_2026_08_01_eval_16_26, docs_session_2026_08_01_diagnosis_retrieval_vs_model, docs_handoff_prompt_retrieval_batas_model [EXTRACTED 1.00]
- **Cross-technology family: availability (2G/4G/5G)** — backend_catalog_metrics_2g_tch_availability_2g, backend_catalog_metrics_availability_cell_availability, backend_catalog_metrics_5g_availability_5g [EXTRACTED 1.00]
- **Cross-technology family: handover_sr (2G/4G/5G)** — backend_catalog_metrics_2g_hosr_2g, backend_catalog_metrics_mobility_ifho_sr, backend_catalog_metrics_5g_nr_mobility_5g [EXTRACTED 1.00]
- **Cross-technology family: payload (2G/4G/5G)** — backend_catalog_metrics_2g_payload_mbyte_2g, backend_catalog_metrics_traffic_payload_mbyte, backend_catalog_metrics_5g_payload_mbyte_5g [EXTRACTED 1.00]

## Communities (67 total, 13 thin omitted)

### Community 0 - "Catalog Loader & Alias Generator"
Cohesion: 0.06
Nodes (55): appendAliasesToYAML(), generateAliases(), Context, main(), Catalog, Catalog, Filter, isPlainNumber() (+47 more)

### Community 1 - "Planner Unit Tests"
Cohesion: 0.07
Nodes (57): T, TestDetectThresholdClause(), TestDetectThresholdClause_ButuhAngka(), TestMinMetricScoreThreshold(), TestThresholdUnmappedLabel(), T, TestDedupeFilters(), TestDedupeFiltersTidakMengubahNilaiAsli() (+49 more)

### Community 2 - "2G KPI Definitions"
Cohesion: 0.07
Nodes (69): DL Quality 0-5 (2G), Handover Success Rate (2G), ICM Interference (2G), Number of TRX (2G), Payload (MByte, 2G), Radio Utilization (2G), SD to TCH Success Rate (2G), SDCCH Blocking (2G) (+61 more)

### Community 3 - "Frontend Chat UI"
Cohesion: 0.06
Nodes (51): metadata, CONTOH, fmtDur(), Home(), newTurn(), PHASE_LABEL, Turn, TurnView() (+43 more)

### Community 4 - "Dimension & Filter Catalog"
Cohesion: 0.07
Nodes (60): Alias uniqueness principle (one phrase must match exactly one catalog item), Dimension: band (attribute, level 0), Dimension: cell, Dimension: cell_name (selectable only), Dimension level hierarchy (cell 1 - site 2 - region 3 - national 4; level 0 = attribute), Dimension: managedelement_name (Managed Element / eNodeB), Dimension: region (level 3), Dimension: sector (real sector number 0..25, attribute) (+52 more)

### Community 5 - "LLM Client Test Doubles"
Cohesion: 0.07
Nodes (38): fakeLLM, slowLLM, Context, fileExists(), getEnv(), getEnvDuration(), getEnvInt(), Duration (+30 more)

### Community 6 - "Eval Harness Scoring"
Cohesion: 0.09
Nodes (53): calcMetricScore(), calcSummary(), dimsMatch(), f1(), filterCases(), filtersEqual(), fmtActualFilters(), fmtFilters() (+45 more)

### Community 7 - "Retriever Cache & Scoring Tests"
Cohesion: 0.09
Nodes (35): T, punya(), TestCacheBasiDitolak(), TestIDKembarPunyaSemuaTipe(), writeCache(), envOr(), T, TestHybridScoreSeparation() (+27 more)

### Community 8 - "HTTP API Router"
Cohesion: 0.10
Nodes (50): askOutcome, RouterConfig, sseEvent, sseFrame, askHandler(), askStreamHandler(), auditAsync(), catalogHandler() (+42 more)

### Community 9 - "Query Executor & Audit Log"
Cohesion: 0.08
Nodes (42): Catalog, Conn, Context, Duration, QueryIntent, IntentToJSON(), New(), NewAuditLog() (+34 more)

### Community 10 - "Cross-Technology Render Tests"
Cohesion: 0.13
Nodes (42): T, punyaGrain(), TestCrossTechDitolak(), TestCrossTechMelengkapiGrid(), TestCrossTechUnion(), TestFamilyPadananLengkap(), TestFamilyTidakLengkapDiisiNull(), TestGolden2G() (+34 more)

### Community 11 - "Frontend Dependencies"
Cohesion: 0.05
Nodes (43): autoprefixer, class-variance-authority, clsx, @codemirror/lang-sql, dependencies, class-variance-authority, clsx, @codemirror/lang-sql (+35 more)

### Community 12 - "TypeScript Config"
Cohesion: 0.07
Nodes (26): compilerOptions, allowJs, esModuleInterop, incremental, isolatedModules, jsx, lib, module (+18 more)

### Community 13 - "Catalog Bootstrap Generator"
Cohesion: 0.21
Nodes (19): balanced(), checkPrefixConsistency(), extract(), guessAliases(), guessUnit(), humanize(), isWordByte(), main() (+11 more)

### Community 14 - "Demo Screenshot Analysis"
Cohesion: 0.15
Nodes (21): cell_availability (Cell Availability KPI), Cross-Technology Metric Conflict (one query cannot span 2G/4G/5G fact tables), Follow-up Refinement Input ("Lanjutkan — misalnya 'sama tapi weekly'"), Indonesian-Language Operator Interface (Bahasa Indonesia prompts and labels), meas_2g_daily (2G daily measurement fact table), meas_4g_daily (4G daily measurement fact table), meas_5g_daily (5G daily measurement fact table), ACCESSIBILITY metric category (CSSR, E-RAB SSR, RRC SSR, 2G TBF/SDCCH/TCH rates) (+13 more)

### Community 15 - "Catalog Schema Contract"
Cohesion: 0.12
Nodes (19): GET /api/v1/catalog, catalog.Catalog (tipe Go), catalog.Dimension (tipe Go), catalog/dimensions.yaml, catalog.Expr (Op + Terms), catalog.Filter (tipe Go), catalog/filters.yaml, catalog/joins.yaml (+11 more)

### Community 16 - "Streaming API & Tech Gate"
Cohesion: 0.16
Nodes (16): POST /api/v1/ask/stream (SSE), planner.DetectTechGaps, detectThresholdClause (HAVING diblokir), cmd/evalrun — metrik & target PoC, eval/gold.yaml — format gold eval, guard.InjectSafety, warnings — cakupan teknologi, batas pengaman, catatan renderer, Anti-pattern repo (+8 more)

### Community 17 - "Demo Script & Eval Decisions"
Cohesion: 0.13
Nodes (16): Intent editor as demo wait-time filler, 10-minute client demo script, Never quote a model name from the docs, Honest demo time budget warning, Bug 2.4 — audit log could never save (`user` is reserved), Decision 3.7 — averages denominated over expect-bearing cases only, First honest eval baseline — 8/20 (40%), Decision 3.3 — memoise context_of and isolate child latency (+8 more)

### Community 18 - "API & Intent Contract"
Cohesion: 0.18
Nodes (15): POST /api/v1/ask, POST /api/v1/execute (SSE meta/rows/done), BuildSchema — dynamic JSON Schema anti-halusinasi, Penanganan tanggal — token relatif di-resolve di Go, docs/LLM_PROVIDERS.md (rujukan), QueryIntent — kontrak LLM ↔ Renderer, StructuredMode per provider (response_format / guided_json / ollama_format), Lima aturan yang tidak boleh dilanggar (+7 more)

### Community 19 - "Client Feedback Fixes"
Cohesion: 0.18
Nodes (15): Client feedback 29/07/2026, Add group-by fields from network & cell tables, No auto-execute on the first prompt, 'Ubah yang saya tangkap' collapsible panel, Bug 2.3 — catalog API emitted Go field names, not JSON keys, Bug 2.8 — dropdown rendered at the bottom of the document, cmd/aliasgen (offline alias expansion), Intent Editor (frontend differentiator) (+7 more)

### Community 20 - "SQL Guard & Golden Tests"
Cohesion: 0.20
Nodes (15): Do not mask parameters as $1 in generated SQL, Bug 2.7 — ValidateIntent never checked dates, cmd/catalogen (SQL → catalog bootstrapper), DL/UL prefix copy-paste bug in client SQL, Golden SQL tests (eval/golden_sql), Guard (SQL safety layer), cmd/m2verify (production number-for-number check), Metric kind taxonomy (counter / ratio / gauge / derived) (+7 more)

### Community 21 - "Catalog Validation Rules"
Cohesion: 0.19
Nodes (14): catalog.Load — validasi loader (gagal keras saat boot), Invarian golden test — ekspresi metric byte-identical, Yang TIDAK boleh dikerjakan model lokal, T18 — Tiga KPI 5G yang belum bisa dibuat, Tabrakan alias ditolak loader (hosr / handover sr), internal/renderer/multitech_test.go, Tiga KPI 5G yang sengaja tidak dimasukkan (2026-07-30), availability_5g (+6 more)

### Community 22 - "Renderer & M2 Verification"
Cohesion: 0.19
Nodes (14): nds(num, denum) — fungsi rasio DB client, Render(intent, catalog) — algoritma renderer, Aturan nomor satu: kompilasi bukan bukti, Gate M2 — cmd/m2verify 1197 sel identik, Nework_cell.csv — sampel 5% yang menyesatkan, unit: percent membuat frontend mengalikan 100, T12 — Tambah dimensi group by dari network_cell, T16 — m2verify: pindahkan SQL referensi ke file (+6 more)

### Community 23 - "SQL Literal Display"
Cohesion: 0.35
Nodes (9): consumeNumber(), escapeSingleQuotes(), formatLiteral(), ReplacePlaceholders(), T, TestEscapeSingleQuotes(), TestFormatLiteral(), TestReplacePlaceholders() (+1 more)

### Community 24 - "M2 Number Verification Tool"
Cohesion: 0.33
Nodes (9): compare(), Conn, Context, indexOf(), loadRefSQL(), main(), runQuery(), toFloat() (+1 more)

### Community 25 - "Dual Database Separation"
Cohesion: 0.29
Nodes (10): App DB vs client KPI DB separation, postgres service (application database), initdb/app — scripts for the application database, initdb/client — scripts for the client KPI database, expose_parts as a verifiability talking point, Bug 2.2 — numeric columns reported as "text" (wrong OIDs), Decision 3.8 — percentages converted at the DISPLAY layer, ai_query_log audit table (+2 more)

### Community 26 - "Database Probe Tool"
Cohesion: 0.44
Nodes (8): Conn, Context, Duration, main(), rows(), runAdhoc(), scalar(), section()

### Community 27 - "Multi-Tech Union & Error Codes"
Cohesion: 0.33
Nodes (9): Kode error API (UNKNOWN_METRIC … SCHEMA_VIOLATION), expose_parts — emit num_/denum_, Metric family — padanan lintas teknologi, catalog/tables.yaml — tabel fakta, internal/renderer/union.go — UNION ALL lintas teknologi, EXPLAIN cost gate tidak efektif di Citus, Multi-teknologi — bukan lagi satu tabel fakta, Pesan error cross-tech ditulis ulang (TestCrossTechDitolak) (+1 more)

### Community 28 - "Anti-Hallucination Principles"
Cohesion: 0.25
Nodes (9): Bug 2.9 — question context lost when answering a clarification, Grouped metric picker inside the clarification box, Bug 2.1 — max_tokens 2048 truncated reasoning, empty content, clarification_needed response path, Dynamic JSON Schema Builder (per-request enum), P2 — LLM Tidak Boleh Mengarang Nama Metric, P5 — Kalau Tidak Yakin, Tanya. Jangan Menebak, Planner (NL → QueryIntent) (+1 more)

### Community 29 - "QueryIntent Types"
Cohesion: 0.25
Nodes (6): BuildSchema(), Filter, OrderSpec, Filter, OrderSpec, QueryIntent

### Community 30 - "Project Documentation Set"
Cohesion: 0.32
Nodes (8): CONTRACTS.md — Skema Data & API, PLAN.md (rujukan), HANDOFF_PROMPT.md — prompt sesi Claude baru, QWEN_TASKS.md — task card model lokal, Blok SYSTEM untuk model lokal, T7 — Chevron 'Ubah yang saya tangkap', Sesi 2026-07-30 — feedback client dikerjakan, Sesi 2026-08-01 — bug pemilihan teknologi, KPI 5G kebuka, UNION

### Community 31 - "Feedback & App DB Tasks"
Cohesion: 0.32
Nodes (8): POST /api/v1/feedback, Skema DB aplikasi (app_user, chat_session, chat_turn, ai_query_log), Dua database — DATABASE_DSN vs APP_DATABASE_DSN, T10 — Pisahkan deploy/initdb client vs app, T11 — Postgres lokal mount initdb/app, T8 — Tambah env APP_DATABASE_DSN, T9 — Alihkan audit & feedback ke DB aplikasi, TestAskNeverExecutes

### Community 32 - "Inference Provider Matrix"
Cohesion: 0.29
Nodes (7): Pemicu migrasi: LM Studio tidak melakukan continuous batching, LM Studio (dev inference provider), Larangan endpoint native LM Studio /api/v1/chat, Ollama (ollama_format structured mode), Larangan `pattern` di JSON Schema (GBNF grammar gagal, HTTP 400), Matriks StructuredMode antar provider, vLLM (prod inference provider)

### Community 33 - "UI Design Decisions"
Cohesion: 0.29
Nodes (7): Conversation-flow UI rework, tailwind darkMode switched to "class", Running duration indicator, Favicon colors pinned while the logo uses currentColor, Model thinking panel (reasoning_content), Decision 3.9 — Trace split out of QueryIntent, App favicon — chat bubble with text lines

### Community 34 - "Render Endpoint & Caching Bugs"
Cohesion: 0.33
Nodes (6): POST /api/v1/render (deterministik, tanpa LLM), Catalog dibaca SEKALI saat boot (tidak ada hot reload), sql_display — nilai literal terpisah dari SQL yang dieksekusi, Bug: cache embedding tidak pernah dianggap basi, Bug: satu ID dua tipe → dimensi tidak pernah dapat skor embedding, Butir 2 — sql_display bocor di frontend, toggle dibuang

### Community 35 - "Client Database Reality"
Cohesion: 0.40
Nodes (6): Multi-RAT scope request (2G / 4G / 5G, possibly combined), Verified client database facts, Citus + columnar storage, EXPLAIN cost gate, public.meas_4g_daily (client fact table), Out-of-scope PoC items (phase 2 upsell)

### Community 36 - "Model & Embedding Stack"
Cohesion: 0.53
Nodes (6): bge-m3 embedding model, LLM_STRUCTURED_MODE provider abstraction, LM Studio (dev inference server), Qwen3-Coder-30B-A3B (MoE local model), vLLM (production inference server), LM Studio dev setup procedure

### Community 37 - "PoC Scope & Definition of Done"
Cohesion: 0.40
Nodes (6): PoC Definition of Done, 5-question demo script, eval/gold.yaml (20 gold questions), PLAN — Offline AI SQL Generator untuk Network KPI, Offline / on-prem constraint, KPI SQL AI (project README)

## Ambiguous Edges - Review These
- `Dimension: site (n.site_id, level 2)` → `g005 - threshold question, must ask for clarification (HAVING out of scope)`  [AMBIGUOUS]
  backend/eval/gold.yaml · relation: references
- `Qwen3-Coder-30B-A3B (MoE local model)` → `LM Studio dev setup procedure`  [AMBIGUOUS]
  README.md · relation: references
- `User NL query: payload, availability, sum of max RRC at region level, last week` → `RRC Setup Success Rate (accessibility KPI chip)`  [AMBIGUOUS]
  docs/image.png · relation: references
- `SDCCH Success Rate (2G)` → `CSSR (Call Setup Success Rate)`  [AMBIGUOUS]
  backend/catalog/metrics/2g.yaml · relation: semantically_similar_to
- `TCH Assignment Success Rate (2G)` → `E-RAB Setup Success Rate`  [AMBIGUOUS]
  backend/catalog/metrics/2g.yaml · relation: semantically_similar_to
- `TCH Drop Rate (2G)` → `NR Drop Rate (5G)`  [AMBIGUOUS]
  backend/catalog/metrics/5g.yaml · relation: semantically_similar_to
- `TCH Traffic (Erlang, 2G)` → `Max Active User (5G)`  [AMBIGUOUS]
  backend/catalog/metrics/2g.yaml · relation: conceptually_related_to
- `User DL Throughput (Mbps, 5G)` → `User DL Throughput (kbps, 4G)`  [AMBIGUOUS]
  backend/catalog/metrics/quality.yaml · relation: semantically_similar_to
- `User UL Throughput (Mbps, 5G)` → `User UL Throughput (kbps, 4G)`  [AMBIGUOUS]
  backend/catalog/metrics/quality.yaml · relation: semantically_similar_to
- `Cell DL Throughput (Mbps, 5G)` → `Cell DL Throughput (kbps, 4G)`  [AMBIGUOUS]
  backend/catalog/metrics/quality.yaml · relation: semantically_similar_to
- `Cell UL Throughput (Mbps, 5G)` → `Cell UL Throughput (kbps, 4G)`  [AMBIGUOUS]
  backend/catalog/metrics/quality.yaml · relation: semantically_similar_to
- `Spectrum Efficiency (5G)` → `Spectral Efficiency (4G)`  [AMBIGUOUS]
  backend/catalog/metrics/quality.yaml · relation: semantically_similar_to
- `NR Drop Rate (5G)` → `E-RAB Drop Rate (4G)`  [AMBIGUOUS]
  backend/catalog/metrics/5g.yaml · relation: semantically_similar_to

## Knowledge Gaps
- **101 isolated node(s):** `kpi-sql-ai/backend`, `RouterConfig`, `sseEvent`, `ColumnMeta`, `embedPayload` (+96 more)
  These have ≤1 connection - possible missing edges or undocumented components.
- **13 thin communities (<3 nodes) omitted from report** — run `graphify query` to explore isolated nodes.

## Suggested Questions
_Questions this graph is uniquely positioned to answer:_

- **What is the exact relationship between `Dimension: site (n.site_id, level 2)` and `g005 - threshold question, must ask for clarification (HAVING out of scope)`?**
  _Edge tagged AMBIGUOUS (relation: references) - confidence is low._
- **What is the exact relationship between `Qwen3-Coder-30B-A3B (MoE local model)` and `LM Studio dev setup procedure`?**
  _Edge tagged AMBIGUOUS (relation: references) - confidence is low._
- **What is the exact relationship between `User NL query: payload, availability, sum of max RRC at region level, last week` and `RRC Setup Success Rate (accessibility KPI chip)`?**
  _Edge tagged AMBIGUOUS (relation: references) - confidence is low._
- **What is the exact relationship between `SDCCH Success Rate (2G)` and `CSSR (Call Setup Success Rate)`?**
  _Edge tagged AMBIGUOUS (relation: semantically_similar_to) - confidence is low._
- **What is the exact relationship between `TCH Assignment Success Rate (2G)` and `E-RAB Setup Success Rate`?**
  _Edge tagged AMBIGUOUS (relation: semantically_similar_to) - confidence is low._
- **What is the exact relationship between `TCH Drop Rate (2G)` and `NR Drop Rate (5G)`?**
  _Edge tagged AMBIGUOUS (relation: semantically_similar_to) - confidence is low._
- **What is the exact relationship between `TCH Traffic (Erlang, 2G)` and `Max Active User (5G)`?**
  _Edge tagged AMBIGUOUS (relation: conceptually_related_to) - confidence is low._