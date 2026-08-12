// API client untuk KPI SQL AI backend.
// Semua endpoint sesuai PLAN.md §4 — generate dan execute terpisah.

import type {
  AskResponse,
  QueryIntent,
  CatalogData,
  ColumnMeta,
  PlanPhase,
  PlanTrace,
} from "./types";

const BASE = "/api/v1";

/**
 * Ajukan pertanyaan ke planner.
 *
 * priorIntent membuat pertanyaan lanjutan bisa dijawab ("sama tapi weekly",
 * "naikin ke level region"). Kirim intent yang sedang tampil di layar; backend
 * memakainya sebagai konteks dan mengembalikan intent LENGKAP hasil perubahan.
 */
export async function askQuestion(
  question: string,
  priorIntent?: QueryIntent | null
): Promise<AskResponse> {
  const res = await fetch(`${BASE}/ask`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({
      question,
      prior_intent: priorIntent ?? undefined,
    }),
  });

  if (!res.ok) {
    const err = await res.json().catch(() => ({ error: "request_failed" }));
    throw new Error(err.message || `Ask failed (${res.status})`);
  }

  return res.json();
}

/**
 * Ajukan pertanyaan dan ikuti prosesnya secara langsung.
 *
 * Sama dengan askQuestion — planner, guard, dan renderer yang dipakai backend
 * identik — bedanya kemajuan dilaporkan selagi berjalan.
 *
 * KENAPA INI ADA: pada model reasoning, jawaban butuh ~60 detik dan 96% token
 * yang diproduksi di rentang itu adalah penalaran. Lewat /ask semuanya tak
 * terlihat; user cuma menatap spinner. Di sini penalarannya mengalir ke layar.
 *
 * Yang mengalir HANYA penalaran. Intent dan SQL tiba sekali, utuh, setelah
 * semua guard lewat — SQL di layar harus selalu SQL yang akan dijalankan.
 *
 * `signal` menghubungkan tombol Stop: membatalkan fetch memutus koneksi, dan
 * backend melihatnya sebagai context canceled lalu berhenti memanggil LLM.
 */
export async function askQuestionStream(
  question: string,
  priorIntent: QueryIntent | null | undefined,
  handlers: AskStreamHandlers,
  signal?: AbortSignal
): Promise<void> {
  const res = await fetch(`${BASE}/ask/stream`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ question, prior_intent: priorIntent ?? undefined }),
    signal,
  });

  // Kegagalan validasi input dibalas JSON biasa, bukan stream.
  if (!res.ok) {
    const err = await res.json().catch(() => ({}));
    handlers.onError(err.message ?? `Permintaan gagal (HTTP ${res.status})`);
    return;
  }

  await consumeSSE(res, (event, data) => {
    switch (event) {
      case "phase": {
        const d = data as { phase: PlanPhase; metrics?: number };
        handlers.onPhase(d.phase, d.metrics);
        break;
      }
      case "thinking":
        handlers.onThinking((data as { delta: string }).delta);
        break;
      case "intent":
        handlers.onIntent(data as QueryIntent);
        break;
      case "sql":
        handlers.onSql(data as AskStreamSql);
        break;
      case "clarification":
        handlers.onClarification(data as AskStreamClarification);
        break;
      case "done":
        handlers.onDone(data as AskStreamDone);
        break;
      case "error":
        handlers.onError(
          (data as { message?: string }).message ?? "Ada yang tidak beres."
        );
        break;
    }
  });
}

export interface AskStreamSql {
  sql: string;
  sql_display?: string;
  args_preview?: unknown[];
  warnings?: string[];
  candidates?: string[];
  chart_hint?: boolean;
}

export interface AskStreamClarification {
  clarification_needed: string;
  suggestions?: string[];
  unmapped?: string[];
  chart_hint?: boolean;
}

export interface AskStreamDone {
  trace?: PlanTrace;
  trace_id?: string;
  duration_ms?: number;
}

export interface AskStreamHandlers {
  onPhase: (phase: PlanPhase, metricCount?: number) => void;
  onThinking: (delta: string) => void;
  onIntent: (intent: QueryIntent) => void;
  onSql: (payload: AskStreamSql) => void;
  onClarification: (payload: AskStreamClarification) => void;
  onDone: (payload: AskStreamDone) => void;
  onError: (message: string) => void;
}

export async function renderIntent(intent: QueryIntent): Promise<{
  sql: string;
  sql_display?: string;
  warnings?: string[];
}> {
  const res = await fetch(`${BASE}/render`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ intent }),
  });

  if (!res.ok) throw new Error(`Render failed (${res.status})`);
  return res.json();
}

/**
 * Jalankan intent dan alirkan hasilnya.
 *
 * Nama event dan bentuk payload di sini HARUS sama persis dengan yang dikirim
 * `executor.RunWithSSE` di backend:
 *
 *   event: meta   data: [{"name":"cssr","type":"numeric"}, ...]
 *   event: rows   data: ["2023-12-01T00:00:00Z", "ENT006", 0.9975, ...]
 *   event: done   data: {"row_count":10}
 *   event: error  data: {"message":"..."}
 *
 * Versi sebelumnya menunggu event bernama "columns"/"row" dan payload baris
 * berupa objek. Ketiganya meleset, jadi setiap baris dibuang diam-diam: query
 * benar-benar jalan di database, tapi tabel di layar selalu kosong.
 *
 * Perhatikan `rows` mengirim SATU baris per event sebagai ARRAY nilai yang
 * urutannya mengikuti `meta` — bukan objek berkunci nama kolom.
 */
export async function executeIntent(
  intent: QueryIntent,
  handlers: ExecuteHandlers
): Promise<void> {
  const res = await fetch(`${BASE}/execute`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ intent }),
  });

  if (!res.ok) {
    const err = await res
      .json()
      .catch(() => ({ message: `Query gagal dijalankan (HTTP ${res.status})` }));
    handlers.onError(err.message ?? `Query gagal dijalankan (HTTP ${res.status})`);
    return;
  }
  if (!res.body) {
    handlers.onError("Server tidak mengirimkan hasil.");
    return;
  }

  await consumeSSE(res, (event, data) => {
    switch (event) {
      case "meta":
        handlers.onMeta(data as ColumnMeta[]);
        break;
      case "rows":
        handlers.onRow(data as unknown[]);
        break;
      case "done":
        handlers.onDone((data as { row_count?: number })?.row_count ?? 0);
        break;
      case "error":
        handlers.onError((data as { message?: string })?.message ?? "Query gagal.");
        break;
    }
  });
}

export interface ExecuteHandlers {
  onMeta: (columns: ColumnMeta[]) => void;
  onRow: (row: unknown[]) => void;
  onDone: (rowCount: number) => void;
  onError: (message: string) => void;
}

export async function exportCSV(intent: QueryIntent): Promise<void> {
  const res = await fetch(`${BASE}/execute`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ intent, format: "csv" }),
  });

  if (!res.ok) throw new Error(`Export failed (${res.status})`);

  const blob = await res.blob();
  const url = window.URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = `kpi-export-${Date.now()}.csv`;
  document.body.appendChild(a);
  a.click();
  window.URL.revokeObjectURL(url);
  document.body.removeChild(a);
}

export async function submitFeedback(
  traceId: string,
  rating: "up" | "down",
  comment: string,
  extra: Record<string, unknown>
): Promise<{ status: string }> {
  const res = await fetch(`${BASE}/feedback`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({
      trace_id: traceId,
      rating,
      comment,
      ...extra,
    }),
  });

  return res.json();
}

export async function fetchCatalog(): Promise<CatalogData | null> {
  try {
    const res = await fetch(`${BASE}/catalog`);
    if (!res.ok) return null;
    return res.json();
  } catch {
    return null;
  }
}

// --- Helpers ---

/**
 * Membaca respons text/event-stream frame demi frame sampai habis.
 *
 * Dipakai bersama oleh /execute dan /ask/stream. Frame SSE dipisah baris
 * kosong, dan sisa potongan terakhir HARUS disimpan di buffer — chunk jaringan
 * bisa terbelah persis di tengah frame, dan frame yang terpotong itu dulu
 * hilang diam-diam.
 */
async function consumeSSE(
  res: Response,
  onEvent: (event: string, data: unknown) => void
): Promise<void> {
  if (!res.body) throw new Error("Server tidak mengirimkan aliran data.");

  const reader = res.body.getReader();
  const decoder = new TextDecoder();
  let buffer = "";

  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;

    buffer += decoder.decode(value, { stream: true });

    const frames = buffer.split("\n\n");
    buffer = frames.pop() ?? "";

    for (const frame of frames) {
      const parsed = parseSSEFrame(frame);
      if (parsed) onEvent(parsed.event, parsed.data);
    }
  }
}

/**
 * Parsing satu frame SSE ("event: <nama>\ndata: <json>").
 *
 * Dibaca baris per baris, bukan lewat satu regex multiline: `data:` boleh
 * muncul lebih dari sekali dalam satu frame dan menurut spesifikasi SSE isinya
 * digabung dengan newline.
 */
function parseSSEFrame(frame: string): { event: string; data: unknown } | null {
  let event = "message";
  const dataLines: string[] = [];

  for (const line of frame.split("\n")) {
    if (line.startsWith("event:")) {
      event = line.slice(6).trim();
    } else if (line.startsWith("data:")) {
      dataLines.push(line.slice(5).trim());
    }
  }
  if (dataLines.length === 0) return null;

  try {
    return { event, data: JSON.parse(dataLines.join("\n")) };
  } catch {
    return null;
  }
}
