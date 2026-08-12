"use client";

import { useState, useCallback, useRef, useEffect } from "react";
import type { QueryIntent, CatalogData, ColumnMeta, PlanTrace, PlanPhase } from "@/lib/types";
import { QuestionInput } from "@/components/QuestionInput";
import { IntentEditor } from "@/components/IntentEditor";
import { SqlViewer } from "@/components/SqlViewer";
import { ResultsTable } from "@/components/ResultsTable";
import { ClarificationBox } from "@/components/ClarificationBox";
import { ThemeToggle } from "@/components/ThemeToggle";
import { Logo } from "@/components/Logo";
import { askQuestionStream, renderIntent, executeIntent, exportCSV, submitFeedback, fetchCatalog } from "@/lib/api";
import { Play, ThumbsUp, ThumbsDown, Loader2, ChevronDown, ChevronRight, Brain, Square } from "lucide-react";

/**
 * Satu giliran percakapan: pertanyaan user + apa yang dihasilkan sistem.
 *
 * Riwayat disimpan sebagai daftar giliran, tapi hanya giliran TERAKHIR yang
 * bisa diedit dan dijalankan. Alasannya jujur: intent tiap giliran diwarisi
 * dari giliran sebelumnya, jadi mengedit giliran lama akan membuat isi layar
 * tidak lagi cocok dengan urutan yang menghasilkannya.
 */
interface Turn {
  id: string;
  question: string;
  /**
   * Pertanyaan yang MEMULAI rantai ini.
   *
   * Saat user menjawab klarifikasi, konteks aslinya harus ikut — kalau tidak,
   * "cek data 4g daily untuk region puma selama sebulan" berubah jadi sekadar
   * "average_cqi": region dan periodenya hilang, lalu planner kembali bertanya
   * hal yang sama. Untuk pertanyaan biasa nilainya sama dengan `question`.
   */
  baseQuestion: string;
  pending: boolean;
  intent: QueryIntent | null;
  sql: string;
  /** SQL dengan nilai literal (bukan $1/$2) — HANYA untuk display. */
  sqlDisplay?: string;
  warnings: string[];
  clarification: { message: string; suggestions?: string[] } | null;
  error: string | null;
  traceId: string;
  trace: PlanTrace | null;
  /**
   * Tahap yang sedang berjalan, dari `/ask/stream`. null = sudah selesai.
   */
  phase: PlanPhase | null;
  /** Jumlah kandidat metric hasil retrieval, dilaporkan pada fase candidates. */
  candidateCount: number | null;
  /**
   * Penalaran model yang tiba potong demi potong SELAGI generasi berjalan.
   *
   * Dipisah dari `trace.reasoning` (yang baru terisi di akhir) karena inilah
   * satu-satunya isi layar selama ~60 detik pertama. Pada model reasoning, 96%
   * token yang diproduksi masuk ke sini.
   */
  thinking: string;
  /** Waktu bulat dari kirim sampai jawaban tampil, diukur di klien. */
  durationMs: number | null;
  columns: ColumnMeta[];
  rows: unknown[][];
  running: boolean;
  rowCount: number | null;
  execMs: number | null;
  feedback: "up" | "down" | null;
}

const CONTOH = [
  "CSSR sama payload per site di region PUMA, Desember 2023",
  "payload per site minggu lalu",
  "cell availability per site Desember 2023, bulanan",
];

function newTurn(question: string, baseQuestion?: string): Turn {
  return {
    id: `${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
    question,
    baseQuestion: baseQuestion ?? question,
    pending: true,
    intent: null,
    sql: "",
    sqlDisplay: undefined,
    warnings: [],
    clarification: null,
    error: null,
    traceId: "",
    trace: null,
    phase: "retrieval",
    candidateCount: null,
    thinking: "",
    durationMs: null,
    columns: [],
    rows: [],
    running: false,
    rowCount: null,
    execMs: null,
    feedback: null,
  };
}

export default function Home() {
  const [turns, setTurns] = useState<Turn[]>([]);
  const [busy, setBusy] = useState(false);
  const [catalog, setCatalog] = useState<CatalogData | null>(null);
  const [showSql, setShowSql] = useState(true);

  const abortRef = useRef<AbortController | null>(null);
  const bottomRef = useRef<HTMLDivElement | null>(null);

  // intentRef menyimpan intent terbaru supaya pertanyaan lanjutan bisa
  // mengirimkannya sebagai konteks tanpa membuat callback dibuat ulang tiap
  // render (yang berisiko menangkap nilai basi).
  const intentRef = useRef<QueryIntent | null>(null);

  useEffect(() => {
    fetchCatalog().then((d) => d && setCatalog(d));
  }, []);

  useEffect(() => {
    bottomRef.current?.scrollIntoView({ behavior: "smooth", block: "end" });
  }, [turns.length]);

  const patch = useCallback((id: string, fields: Partial<Turn>) => {
    setTurns((prev) => prev.map((t) => (t.id === id ? { ...t, ...fields } : t)));
  }, []);

  const handleAsk = useCallback(async (q: string, baseQuestion?: string) => {
    const turn = newTurn(q, baseQuestion);
    setTurns((prev) => [...prev, turn]);
    setBusy(true);

    abortRef.current?.abort();
    const ctrl = new AbortController();
    abortRef.current = ctrl;

    // Diukur di klien, bukan diambil dari duration_ms backend: yang dirasakan
    // user termasuk waktu di jaringan dan proxy, dan justru di proxy itulah
    // request pernah mati diam-diam di 30 detik.
    const t0 = performance.now();
    const elapsed = () => Math.round(performance.now() - t0);

    // Apakah giliran ini sudah punya akhir yang jelas (`done` atau `error`).
    //
    // Stream BISA berakhir tanpa keduanya — koneksi putus, proxy memotong, atau
    // deadline server habis di tengah jalan. Tanpa penanda ini `pending` tidak
    // pernah dimatikan dan spinner berputar selamanya sementara backend sudah
    // lama berhenti. Pernah terjadi: penghitung menunjuk 856 detik padahal
    // stream-nya mati di detik ~330.
    let settled = false;

    try {
      await askQuestionStream(q, intentRef.current, {
        onPhase: (phase, metricCount) =>
          patch(turn.id, {
            phase,
            ...(metricCount !== undefined ? { candidateCount: metricCount } : {}),
          }),

        // Potongan penalaran di-append lewat updater fungsional, bukan `patch`:
        // delta datang ratusan kali beruntun (terukur ~36 ms sekali), jadi
        // menulis dari salinan state yang tertangkap closure akan menelan
        // sebagian besar isinya.
        onThinking: (delta) =>
          setTurns((prev) =>
            prev.map((t) => (t.id === turn.id ? { ...t, thinking: t.thinking + delta } : t)),
          ),

        onIntent: (intent) => {
          intentRef.current = intent;
          patch(turn.id, { intent });
        },

        // SQL dari backend dipakai apa adanya — tidak pernah dirender ulang di
        // sini. Kalau layar menampilkan SQL yang berbeda dari yang dihasilkan
        // backend, P4 (SQL selalu bisa dipercaya) langsung gugur.
        onSql: (payload) =>
          patch(turn.id, {
            sql: payload.sql,
            // sql_display WAJIB ikut disimpan, bukan hanya saat intent diedit.
            // Tanpa ini pertanyaan pertama selalu tampil dengan $1/$2 — versi
            // literal baru muncul setelah user menyentuh intent editor,
            // padahal justru tampilan pertama itu yang dibaca client.
            sqlDisplay: payload.sql_display,
            warnings: payload.warnings ?? [],
          }),

        onClarification: (payload) =>
          patch(turn.id, {
            clarification: {
              message: payload.clarification_needed,
              suggestions: payload.suggestions,
            },
          }),

        onDone: (payload) => {
          settled = true;
          patch(turn.id, {
            pending: false,
            phase: null,
            durationMs: elapsed(),
            trace: payload.trace ?? null,
            traceId: payload.trace_id ?? "",
          });
        },

        onError: (message) => {
          settled = true;
          patch(turn.id, {
            pending: false,
            phase: null,
            durationMs: elapsed(),
            error: message,
          });
        },
      }, ctrl.signal);

      // Jaring pengaman: stream habis tanpa frame penutup.
      if (!settled) {
        settled = true;
        patch(turn.id, {
          pending: false,
          phase: null,
          durationMs: elapsed(),
          error:
            "Koneksi ke server terputus sebelum jawaban selesai. " +
            "Coba lagi, atau persempit pertanyaannya kalau ini berulang.",
        });
      }
    } catch (err: unknown) {
      // Pembatalan oleh user bukan kegagalan — jangan tampilkan sebagai error.
      if (err instanceof DOMException && err.name === "AbortError") {
        patch(turn.id, { pending: false, phase: null, durationMs: elapsed() });
      } else {
        patch(turn.id, {
          pending: false,
          phase: null,
          durationMs: elapsed(),
          error: err instanceof Error ? err.message : "Ada yang tidak beres.",
        });
      }
    } finally {
      setBusy(false);
      // Controller giliran ini hanya dilepas kalau belum digantikan giliran
      // berikutnya — kalau tidak, tombol Stop giliran baru ikut mati.
      if (abortRef.current === ctrl) abortRef.current = null;
    }
  }, [patch]);

  const handleStop = useCallback(() => {
    abortRef.current?.abort();
  }, []);

  const handleIntentChange = useCallback(async (id: string, next: QueryIntent) => {
    intentRef.current = next;
    patch(id, { intent: next, error: null });
    try {
      const rendered = await renderIntent(next);
      patch(id, { sql: rendered.sql, sqlDisplay: rendered.sql_display, warnings: rendered.warnings ?? [] });
    } catch (err: unknown) {
      patch(id, { error: err instanceof Error ? err.message : "Gagal menyusun ulang SQL." });
    }
  }, [patch]);

  const handleExecute = useCallback(async (turn: Turn) => {
    if (!turn.intent) return;
    patch(turn.id, { running: true, error: null, columns: [], rows: [], rowCount: null, execMs: null });

    const t0 = performance.now();

    try {
      await executeIntent(turn.intent, {
        onMeta: (columns) => patch(turn.id, { columns }),
        // Baris di-append lewat updater fungsional, bukan lewat `patch`:
        // event `rows` datang satu per satu dan berurutan cepat, jadi menulis
        // dari salinan state yang tertangkap closure akan menghilangkan baris.
        onRow: (row) =>
          setTurns((prev) =>
            prev.map((t) => (t.id === turn.id ? { ...t, rows: [...t.rows, row] } : t)),
          ),
        onDone: (rowCount) =>
          patch(turn.id, {
            running: false,
            rowCount,
            execMs: Math.round(performance.now() - t0),
          }),
        onError: (message) =>
          patch(turn.id, {
            running: false,
            error: message,
            execMs: Math.round(performance.now() - t0),
          }),
      });
    } catch (err: unknown) {
      patch(turn.id, {
        running: false,
        error: err instanceof Error ? err.message : "Query gagal dijalankan.",
        execMs: Math.round(performance.now() - t0),
      });
    }
  }, [patch]);

  const handleFeedback = useCallback(async (turn: Turn, rating: "up" | "down") => {
    if (!turn.traceId || !turn.intent) return;
    patch(turn.id, { feedback: rating });
    try {
      await submitFeedback(turn.traceId, rating, "", {
        question: turn.question,
        intent_json: JSON.stringify(turn.intent),
        sql: turn.sql,
      });
    } catch {
      // Feedback bersifat pelengkap — kegagalannya tidak perlu mengganggu user.
    }
  }, [patch]);

  const lastId = turns[turns.length - 1]?.id;

  return (
    <div className="flex h-screen flex-col bg-background">
      <header className="flex items-center gap-2.5 border-b border-input px-4 py-2.5">
        <Logo className="h-5 w-5" />
        <span className="text-sm font-semibold tracking-tight">Tanya Data</span>
        <span className="flex items-center gap-1.5 text-xs text-muted-foreground">
          <span className="h-1.5 w-1.5 rounded-full bg-emerald-500" />
          lokal
        </span>
        <div className="ml-auto">
          <ThemeToggle />
        </div>
      </header>

      <div className="flex-1 overflow-y-auto">
        <div className="mx-auto w-full max-w-3xl px-4 py-6">
          {turns.length === 0 ? (
            <div className="pt-16">
              <Logo className="mb-4 h-8 w-8 text-muted-foreground" />
              <h2 className="text-xl font-medium tracking-tight">Mau lihat data apa?</h2>
              <p className="mt-1.5 text-sm text-muted-foreground">
                Tulis dengan bahasa biasa. Saya susun query-nya, kamu yang periksa
                sebelum dijalankan.
              </p>
              <div className="mt-6 space-y-1.5">
                {CONTOH.map((c) => (
                  <button
                    key={c}
                    onClick={() => handleAsk(c)}
                    className="block w-full rounded-lg border border-input px-3 py-2.5 text-left text-sm text-muted-foreground transition-colors hover:border-foreground/25 hover:text-foreground"
                  >
                    {c}
                  </button>
                ))}
              </div>
            </div>
          ) : (
            <div className="space-y-8">
              {turns.map((turn) => (
                <TurnView
                  key={turn.id}
                  turn={turn}
                  active={turn.id === lastId}
                  catalog={catalog}
                  showSql={showSql}
                  onToggleSql={() => setShowSql((v) => !v)}
                  onIntentChange={(next) => handleIntentChange(turn.id, next)}
                  onExecute={() => handleExecute(turn)}
                  onExportCSV={() => turn.intent && exportCSV(turn.intent)}
                  onFeedback={(r) => handleFeedback(turn, r)}
                  onStop={handleStop}
                  // Pertanyaan ASAL rantai ini yang dikirim ulang, bukan
                  // jawaban terakhir user. Kalau memakai `turn.question`,
                  // balasan seperti "semua metric" ikut jadi konteks dan
                  // region maupun periode dari pertanyaan pertama hilang.
                  onApplyMetrics={(ids) =>
                    handleAsk(`${turn.baseQuestion} — metric: ${ids.join(", ")}`, turn.baseQuestion)
                  }
                />
              ))}
            </div>
          )}
          <div ref={bottomRef} />
        </div>
      </div>

      <div className="border-t border-input bg-background">
        <div className="mx-auto w-full max-w-3xl px-4 py-3">
          <QuestionInput
            disabled={busy}
            onSubmit={handleAsk}
            placeholder={
              turns.length === 0
                ? "Tanya apa saja tentang datanya…"
                : "Lanjutkan — misalnya “sama tapi weekly”"
            }
          />
          <p className="mt-1.5 text-center text-[11px] text-muted-foreground/70">
            Query ditampilkan dulu sebelum dijalankan. Periksa sebelum dipakai.
          </p>
        </div>
      </div>
    </div>
  );
}

function fmtDur(ms: number): string {
  if (ms < 1000) return `${ms} ms`;
  const s = ms / 1000;
  return s < 10 ? `${s.toFixed(1)} detik` : `${Math.round(s)} detik`;
}

const PHASE_LABEL: Record<PlanPhase, string> = {
  retrieval: "Mencari metric yang cocok…",
  candidates: "Kandidat ketemu",
  thinking: "Model sedang menalar…",
  validating: "Memeriksa hasil ke katalog…",
  retry: "Hasil belum pas — mencoba sekali lagi…",
  rendering: "Menyusun SQL…",
};

/**
 * Penalaran model yang mengalir, dengan tampilan yang sengaja diredam.
 *
 * Isinya prosa bebas dari model — dan pada model ini keluarnya dalam Bahasa
 * Inggris meski aplikasinya berbahasa Indonesia. Ditampilkan untuk transparansi
 * dan supaya menunggu terasa hidup, BUKAN sebagai jawaban. Karena itu font-nya
 * kecil, warnanya redup, dan kotaknya tidak pernah lebih tinggi dari 9rem.
 *
 * JANGAN pernah memparsing isi ini atau menjadikannya dasar keputusan apa pun.
 */
function ThinkingStream({ text }: { text: string }) {
  const boxRef = useRef<HTMLDivElement | null>(null);

  // Ikut turun otomatis mengikuti teks baru. Tanpa ini, isi yang mengalir
  // langsung keluar dari area pandang dan yang terlihat cuma paragraf pertama
  // yang diam — persis kesan "menggantung" yang mau dihilangkan.
  useEffect(() => {
    const el = boxRef.current;
    if (el) el.scrollTop = el.scrollHeight;
  }, [text]);

  return (
    <div
      ref={boxRef}
      className="max-h-36 overflow-y-auto rounded-lg border border-input/60 bg-muted/30 px-3 py-2"
    >
      <p className="whitespace-pre-wrap text-[11px] leading-relaxed text-muted-foreground/80">
        {text}
      </p>
    </div>
  );
}

/**
 * Indikator tunggu: tahap yang sedang berjalan, penghitung detik, tombol Stop,
 * dan penalaran model yang mengalir.
 *
 * Angka yang bergerak dan teks yang bertambah itu inti komponen ini, bukan
 * hiasan: jawaban makan ~60 detik pada model reasoning, dan spinner diam
 * selama itu tidak bisa dibedakan dari aplikasi yang menggantung.
 */
function LiveProgress({
  phase,
  candidateCount,
  thinking,
  onStop,
}: {
  phase: PlanPhase | null;
  candidateCount: number | null;
  thinking: string;
  onStop: () => void;
}) {
  const [ms, setMs] = useState(0);

  useEffect(() => {
    const t0 = performance.now();
    const id = setInterval(() => setMs(performance.now() - t0), 100);
    return () => clearInterval(id);
  }, []);

  const label =
    phase === "candidates" && candidateCount !== null
      ? `${candidateCount} kandidat metric ketemu`
      : phase
        ? PHASE_LABEL[phase]
        : "Menyusun query…";

  return (
    <div className="space-y-2">
      <div className="flex items-center gap-2 text-sm text-muted-foreground">
        <Loader2 className="h-3.5 w-3.5 animate-spin" />
        <span>{label}</span>
        <span className="font-mono text-xs tabular-nums">{(ms / 1000).toFixed(1)}s</span>
        <button
          onClick={onStop}
          className="ml-auto inline-flex items-center gap-1 rounded-md border border-input px-2 py-1 text-xs transition-colors hover:text-foreground"
        >
          <Square className="h-3 w-3" />
          Stop
        </button>
      </div>

      {thinking && <ThinkingStream text={thinking} />}
    </div>
  );
}

function TurnView({
  turn,
  active,
  catalog,
  showSql,
  onToggleSql,
  onIntentChange,
  onExecute,
  onExportCSV,
  onFeedback,
  onApplyMetrics,
  onStop,
}: {
  turn: Turn;
  active: boolean;
  catalog: CatalogData | null;
  showSql: boolean;
  onToggleSql: () => void;
  onIntentChange: (next: QueryIntent) => void;
  onExecute: () => void;
  onExportCSV: () => void;
  onFeedback: (r: "up" | "down") => void;
  onApplyMetrics: (ids: string[]) => void;
  onStop: () => void;
}) {
  return (
    <div className="space-y-3">
      {/* Pertanyaan */}
      <div className="flex justify-end">
        <div className="max-w-[80%] rounded-2xl rounded-br-md bg-muted px-3.5 py-2 text-sm">
          {turn.question}
        </div>
      </div>

      {turn.pending && (
        <LiveProgress
          phase={turn.phase}
          candidateCount={turn.candidateCount}
          thinking={turn.thinking}
          onStop={onStop}
        />
      )}

      {!turn.pending && turn.durationMs !== null && (
        <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted-foreground">
          <span>
            {turn.error ? "Berhenti" : turn.clarification ? "Perlu dipertegas" : "Query siap"} dalam{" "}
            <span className="font-medium text-foreground">{fmtDur(turn.durationMs)}</span>
          </span>
          {turn.trace && turn.trace.llm_calls === 0 && (
            <span className="rounded-full border border-input px-1.5 py-0.5">tanpa LLM</span>
          )}
          {turn.trace && turn.trace.llm_calls > 1 && (
            <span className="rounded-full border border-input px-1.5 py-0.5">
              {turn.trace.llm_calls}× percobaan
            </span>
          )}
          {!!turn.trace?.reasoning_tokens && (
            <span>{turn.trace.reasoning_tokens.toLocaleString("id-ID")} token berpikir</span>
          )}
        </div>
      )}

      {/* Setelah selesai, penalaran yang tadi mengalir dilipat kembali jadi satu
          baris. Membiarkannya terbuka membuat jawaban yang sebenarnya — SQL —
          terdorong jauh ke bawah layar oleh ribuan kata yang sudah dibaca. */}
      {!turn.pending && (turn.thinking || turn.trace?.reasoning) && (
        <details className="rounded-xl border border-input">
          <summary className="flex cursor-pointer list-none items-center gap-1.5 px-3 py-2 text-xs text-muted-foreground transition-colors hover:text-foreground">
            <Brain className="h-3.5 w-3.5" />
            Proses berpikir model
          </summary>
          {/* Prosa bebas dari model, BUKAN bagian dari kontrak. Ditampilkan
              apa adanya untuk transparansi — jangan pernah diparsing atau
              dijadikan dasar keputusan apa pun di kode. */}
          <div className="max-h-64 overflow-auto border-t border-input px-3 py-2">
            <p className="whitespace-pre-wrap text-xs leading-relaxed text-muted-foreground">
              {turn.thinking || turn.trace?.reasoning}
            </p>
          </div>
        </details>
      )}

      {turn.clarification && (
        <ClarificationBox
          message={turn.clarification.message}
          suggestions={turn.clarification.suggestions}
          catalog={catalog}
          onApply={active ? onApplyMetrics : undefined}
        />
      )}

      {turn.error && !turn.pending && (
        <p className="rounded-lg border border-red-200 bg-red-50 px-3 py-2 text-sm text-red-700 dark:border-red-900 dark:bg-red-950/30 dark:text-red-400">
          {turn.error}
        </p>
      )}

      {turn.intent && !turn.pending && (
        <div className="space-y-3">
          {/* Peringatan berdiri DI LUAR panel SQL yang bisa dilipat.
              Isinya soal jawabannya — "hasil ini tidak mencakup 5G", "LIMIT
              ditambahkan" — bukan soal bentuk SQL-nya. Menaruhnya di dalam
              panel berarti sekali user melipat panel itu, peringatan yang
              justru mengaku "jawaban ini tidak lengkap" ikut menghilang. */}
          {turn.warnings.length > 0 && (
            <div className="rounded-xl border border-amber-300 bg-amber-50 px-3 py-2 dark:border-amber-900 dark:bg-amber-950/30">
              {turn.warnings.map((w, i) => (
                <p key={i} className="text-xs leading-relaxed text-amber-800 dark:text-amber-400">
                  {w}
                </p>
              ))}
            </div>
          )}

          <div className="overflow-hidden rounded-xl border border-input">
            <button
              onClick={onToggleSql}
              className="flex w-full items-center gap-1.5 px-3 py-2 text-xs text-muted-foreground transition-colors hover:text-foreground"
            >
              {showSql ? <ChevronDown className="h-3.5 w-3.5" /> : <ChevronRight className="h-3.5 w-3.5" />}
              Query yang akan dijalankan
            </button>
            {showSql && (
              <div className="border-t border-input">
                <SqlViewer sql={turn.sql} sqlDisplay={turn.sqlDisplay} />
              </div>
            )}
          </div>

          {active && (
            <>
              <details className="group rounded-xl border border-input">
                <summary className="flex cursor-pointer list-none items-center gap-1.5 px-3 py-2 text-xs text-muted-foreground transition-colors hover:text-foreground">
                  <ChevronDown className="h-3.5 w-3.5 transition-transform group-open:rotate-180" />
                  Ubah yang saya tangkap
                </summary>
                <div className="border-t border-input p-3">
                  <IntentEditor intent={turn.intent} onChange={onIntentChange} catalog={catalog} />
                </div>
              </details>

              <div className="flex items-center gap-2">
                <button
                  onClick={onExecute}
                  disabled={turn.running || !turn.intent.metrics.length}
                  className="inline-flex items-center gap-1.5 rounded-lg bg-foreground px-3 py-1.5 text-sm font-medium text-background transition-opacity disabled:opacity-40"
                >
                  {turn.running ? (
                    <Loader2 className="h-3.5 w-3.5 animate-spin" />
                  ) : (
                    <Play className="h-3.5 w-3.5" />
                  )}
                  Jalankan
                </button>

                {turn.traceId && turn.rows.length > 0 && (
                  <div className="ml-auto flex items-center gap-0.5">
                    <button
                      onClick={() => onFeedback("up")}
                      aria-label="Hasilnya sesuai"
                      className={`rounded-md p-1.5 transition-colors ${
                        turn.feedback === "up"
                          ? "text-emerald-600"
                          : "text-muted-foreground hover:text-foreground"
                      }`}
                    >
                      <ThumbsUp className="h-3.5 w-3.5" />
                    </button>
                    <button
                      onClick={() => onFeedback("down")}
                      aria-label="Hasilnya meleset"
                      className={`rounded-md p-1.5 transition-colors ${
                        turn.feedback === "down"
                          ? "text-red-600"
                          : "text-muted-foreground hover:text-foreground"
                      }`}
                    >
                      <ThumbsDown className="h-3.5 w-3.5" />
                    </button>
                  </div>
                )}
              </div>
            </>
          )}

          {(turn.columns.length > 0 || turn.running) && (
            <div className="space-y-1.5">
              <div className="max-h-[420px] overflow-hidden rounded-xl border border-input">
                <ResultsTable
                  columns={turn.columns}
                  rows={turn.rows}
                  loading={turn.running}
                  error={undefined}
                  onExportCSV={onExportCSV}
                  catalog={catalog}
                />
              </div>
              {turn.execMs !== null && !turn.running && (
                <p className="text-xs text-muted-foreground">
                  {turn.rowCount?.toLocaleString("id-ID") ?? turn.rows.length} baris dalam{" "}
                  <span className="font-medium text-foreground">{fmtDur(turn.execMs)}</span>
                </p>
              )}
            </div>
          )}
        </div>
      )}
    </div>
  );
}
