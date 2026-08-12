// Type definitions for KPI SQL AI frontend — mirrors backend planner.QueryIntent

export interface Filter {
  field: string;
  operator: "eq" | "in" | "not_in" | "like";
  values: string[];
}

export interface OrderSpec {
  field: string;
  dir: "asc" | "desc";
}

export interface QueryIntent {
  metrics: string[];
  dimensions: string[];
  /**
   * Varian tabel fakta, ORTOGONAL terhadap teknologi metric.
   *
   * Kosong/undefined diperlakukan backend sebagai "daily" — itu perilaku yang
   * disengaja, bukan kelalaian: field ini opsional di JSON Schema supaya
   * pertanyaan biasa tidak perlu memutuskan varian sama sekali.
   */
  table_variant?: "daily" | "hourly" | "bh_activeuser";
  /**
   * "hour" HANYA sah bersama table_variant "hourly"; backend menolak
   * kombinasi lain lewat ValidateIntent.
   */
  time_grain: "hour" | "day" | "week" | "month";
  date_from: string;
  date_to: string;
  filters: Filter[];
  order_by?: OrderSpec[];
  limit?: number;
  clarification_needed?: string;
  unmapped?: string[];
}

/** Satu kolom hasil query, sesuai `event: meta` dari backend. */
export interface ColumnMeta {
  name: string;
  type: "date" | "numeric" | "boolean" | "text" | string;
  unit?: string;
}

/**
 * Tahap pipeline yang sedang berjalan, dilaporkan `/ask/stream`.
 *
 * Nilainya HARUS sama persis dengan konstanta planner.Phase di backend
 * (internal/planner/planner.go) — plus "rendering", yang diemit handler
 * setelah planner selesai dan guard mulai bekerja.
 */
export type PlanPhase =
  | "retrieval"
  | "candidates"
  | "thinking"
  | "validating"
  | "retry"
  | "rendering";

/**
 * Jejak proses dari planner. Bukan bagian dari intent — hanya untuk
 * ditampilkan. `reasoning` kosong kalau modelnya non-reasoning, atau kalau
 * jawabannya datang dari gate ambiguitas yang tidak memanggil LLM sama sekali.
 */
export interface PlanTrace {
  reasoning?: string;
  reasoning_tokens?: number;
  prompt_tokens?: number;
  output_tokens?: number;
  llm_duration_ms?: number;
  llm_calls: number;
}

export interface AskResponse {
  intent: QueryIntent;
  sql: string;
  /** SQL dengan nilai literal (bukan $1/$2) — HANYA untuk display. */
  sql_display?: string;
  args_preview?: unknown[];
  explain?: Record<string, unknown>;
  warnings?: string[];
  candidates?: string[];
  chart_hint?: boolean;
  trace?: PlanTrace;
  trace_id?: string;
  duration_ms?: number;
  error?: string;
  message?: string;
  clarification_needed?: string;
  suggestions?: string[];
}

export interface CatalogData {
  metrics: Record<string, MetricInfo>;
  dimensions: Record<string, DimensionInfo>;
  filters: Record<string, FilterInfo>;
  tables: Record<string, TableInfo>;
}

export interface MetricInfo {
  id: string;
  label: string;
  aliases?: string[];
  category?: string;
  kind?: string;
  unit?: string;
  notes?: string;
  /** Tabel fakta metric ini. Dipakai mengelompokkan picker per teknologi. */
  table?: string;
  /**
   * Penanda padanan lintas teknologi (payload 2G/4G/5G semua ber-family
   * `payload`). Di query gabungan, NAMA FAMILY-lah yang jadi nama kolom hasil —
   * bukan ID metric — jadi ini yang dipakai mencari satuan kolom tersebut.
   */
  family?: string;
}

export interface DimensionInfo {
  id: string;
  label: string;
  aliases?: string[];
  level?: number;
  /**
   * Hanya boleh ikut sebagai companion, tidak berdiri sendiri sebagai grouping.
   * Backend MENOLAK intent yang memakainya (planner.ValidateIntent), jadi
   * dimensi seperti ini tidak boleh muncul di picker.
   */
  selectable_only?: boolean;
}

export interface FilterInfo {
  id: string;
  label: string;
  aliases?: string[];
  type?: string;
  operators?: string[];
}

export interface TableInfo {
  id: string;
  alias?: string;
  description?: string;
}
