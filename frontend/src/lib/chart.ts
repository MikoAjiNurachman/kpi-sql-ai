// Chart specification builder — pure functions, no React/DOM/SVG.
//
// Dari kolom + baris hasil query, menghasilkan deskripsi chart yang bisa
// dikonsumsi komponen renderer (Recharts, D3, dll). Tidak ada agregasi:
// setiap baris sumber jadi satu titik/bar. Aturan chart #1.

import type { CatalogData, ColumnMeta } from "@/lib/types";
import { buildUnitIndex, toDisplayNumber } from "./units";

export type ChartKind = "line" | "bar";

export interface ChartPoint {
  /** Label sumbu X, sudah jadi teks. */
  x: string;
  /** Nilai SIAP TAMPIL (percent sudah dikali 100). null = tidak digambar. */
  y: number | null;
}

export interface ChartSeries {
  label: string;
  points: ChartPoint[];
}

export interface ChartPanel {
  kind: ChartKind;
  title: string;
  /** Satuan sumbu Y apa adanya dari catalog. "percent" -> sumbu ditulis %. */
  unit?: string;
  series: ChartSeries[];
  /** Catatan kalau ada yang DIPOTONG. Wajib ditampilkan kalau terisi. */
  note?: string;
}

export interface ChartSpec {
  panels: ChartPanel[];
  /** Kenapa tidak ada panel. Ditampilkan apa adanya ke user. */
  reason?: string;
}

/** Lebih dari ini, warna akan terpaksa diputar ulang — dilarang. */
export const MAX_SERIES = 6;
/** Bar lebih dari ini tidak terbaca pada lebar panel 720px. */
export const MAX_BARS = 30;

// ── Public API ────────────────────────────────────────────────────────

export function pickChart(
  columns: ColumnMeta[],
  rows: unknown[][],
  catalog: CatalogData | null,
): ChartSpec {
  // Build unit index from catalog for series identification (rule #2)
  const units = buildUnitIndex(catalog);

  // Rule #1 — find X column ("date" or "period" from periodAlias renderer)
  const xColIdx = columns.findIndex(
    (c) => c.name === "date" || c.name === "period",
  );
  const kind: ChartKind = xColIdx >= 0 ? "line" : "bar";

  // Rule #2 — series cols: numeric + in unit index - num_/denum_ prefixes
  const serieCols: ColumnMeta[] = [];
  for (const col of columns) {
    if (col.type !== "numeric") continue;
    if (!units.has(col.name)) continue;
    if (col.name.startsWith("num_") || col.name.startsWith("denum_")) continue;
    serieCols.push(col);
  }

  // Rule #10 — no series columns means nothing to chart
  if (serieCols.length === 0) {
    return { panels: [], reason: "Tidak ada kolom KPI yang bisa digambar." };
  }

  // Build name→index map for safe row indexing (TS needs numeric index on unknown[])
  const colIndex = new Map<string, number>();
  for (let i = 0; i < columns.length; i++) {
    colIndex.set(columns[i].name, i);
  }

  // Rule #3 — category columns = remaining non-X, non-serie columns
  const serieNames = new Set(serieCols.map((c) => c.name));
  const catColIdxs = columns
    .map((c, i) => i)
    .filter(
      (i) => i !== xColIdx && !serieNames.has(columns[i].name),
    );

  // Build map: row index -> category label (joined with " · ")
  const catLabels = new Map<number, string>();
  if (catColIdxs.length > 0) {
    for (let r = 0; r < rows.length; r++) {
      catLabels.set(
        r,
        catColIdxs.map((i) => String(rows[r][i] ?? "")).join(" · "),
      );
    }
  }

  if (kind === "line") {
    return buildLineChart(xColIdx, serieCols, rows, colIndex, catLabels, units);
  } else {
    return buildBarChart(serieCols, rows, colIndex, catLabels, units);
  }
}

// ── Line chart (rule #5) ─────────────────────────────────────────────

function buildLineChart(
  xColIdx: number,
  serieCols: ColumnMeta[],
  rows: unknown[][],
  colIndex: Map<string, number>,
  catLabels: Map<number, string>,
  units: Map<string, string>,
): ChartSpec {
  // Rule #9 — line needs ≥2 unique X values (checked before processing)
  const xSet = new Set<string>();
  for (const row of rows) {
    if (xColIdx >= 0) xSet.add(formatXLabel(row[xColIdx]));
  }

  if (xSet.size < 2) {
    return { panels: [], reason: "Cuma ada satu periode — grafik garis butuh minimal dua." };
  }

  const xOrder = [...xSet]; // preserve encounter order from loop above

  // Rule #5 — one panel PER UNIT. Series inside = metric × category.
  interface UnitPanelData {
    cols: ColumnMeta[];
    series: ChartSeries[];
    note?: string;
  }

  const unitPanels = new Map<string, UnitPanelData>();

  for (const col of serieCols) {
    const unit = col.unit ?? units.get(col.name) ?? "raw";
    let panelData = unitPanels.get(unit);
    if (!panelData) {
      panelData = { cols: [], series: [] };
      unitPanels.set(unit, panelData);
    }
    panelData.cols.push(col);

    const colIdx = colIndex.get(col.name)!;

    // Group rows by (X value, category label) -> collect Y values
    const grouped = new Map<string, Map<string, ChartPoint[]>>();
    for (let r = 0; r < rows.length; r++) {
      if (xColIdx < 0) continue;
      const x = formatXLabel(rows[r][xColIdx]);
      const cat = catLabels.get(r) ?? "";
      const val = rows[r][colIdx];
      const y = toY(val, unit);

      if (!grouped.has(x)) grouped.set(x, new Map());
      const xGroup = grouped.get(x)!;
      if (!xGroup.has(cat)) xGroup.set(cat, []);
      xGroup.get(cat)!.push({ x, y });
    }

    // Build one series per (metric × category), preserving X row order
    for (const [cat, pts] of grouped) {
      panelData.series.push({
        label: `${col.name}${cat ? ": " + cat : ""}`,
        points: xOrder.map((x) => {
          const seriesPts = pts.get(x);
          return seriesPts ? seriesPts[0] : { x, y: null };
        }),
      });
    }

    // Rule #7 — per-panel series cap (follow row order)
    if (panelData.series.length > MAX_SERIES) {
      const total = panelData.series.length;
      panelData.series = panelData.series.slice(0, MAX_SERIES);
      panelData.note = `Menampilkan ${MAX_SERIES} dari ${total} seri — pertajam filter atau kurangi dimensi.`;
    }
  }

  // Assemble final panels from grouped unit data
  const panels: ChartPanel[] = [];
  for (const [unit, data] of unitPanels) {
    if (data.series.length === 0) continue;
    const metricLabels = [...new Set(data.cols.map((c) => c.name))];
    panels.push({
      kind: "line",
      title: metricLabels.join(", "),
      unit,
      series: data.series,
      note: data.note,
    });
  }

  if (panels.length === 0) {
    return {
      panels: [],
      reason: "Semua nilai KPI kosong — tidak ada data untuk digambar.",
    };
  }

  return { panels };
}

// ── Bar chart (rule #6) ──────────────────────────────────────────────

function buildBarChart(
  serieCols: ColumnMeta[],
  rows: unknown[][],
  colIndex: Map<string, number>,
  catLabels: Map<number, string>,
  units: Map<string, string>,
): ChartSpec {
  // Rule #9 — bar needs ≥1 row
  if (rows.length === 0) {
    return { panels: [], reason: "Tidak ada data untuk digambar." };
  }

  const panels: ChartPanel[] = [];

  for (const col of serieCols) {
    const unit = col.unit ?? units.get(col.name) ?? "raw";
    const colIdx = colIndex.get(col.name)!;

    // Collect unique category labels in row order + build points per metric
    const seenLabels = new Set<string>();
    const labelOrder: string[] = [];
    const pointsMap = new Map<string, ChartPoint[]>();

    for (let r = 0; r < rows.length; r++) {
      const cat = catLabels.get(r) ?? "";
      if (!seenLabels.has(cat)) {
        seenLabels.add(cat);
        labelOrder.push(cat);
        pointsMap.set(cat, []);
      }
      const val = rows[r][colIdx];
      const y = toY(val, unit);

      pointsMap.get(cat)!.push({ x: cat, y });
    }

    // Build single series per metric (rule #6: one series only)
    const points: ChartPoint[] = labelOrder.map((cat) => {
      const pts = pointsMap.get(cat)!;
      // Multiple rows with same category -> last row wins (no aggregation!)
      return pts[pts.length - 1];
    });

    if (points.length === 0) continue;

    let note: string | undefined;

    // Rule #8 — bar cap per panel (truncate, no aggregation)
    if (points.length > MAX_BARS) {
      const total = points.length;
      note = `Menampilkan ${MAX_BARS} dari ${total} baris teratas.`;
    }

    panels.push({
      kind: "bar",
      title: col.name,
      unit,
      series: [{ label: col.name, points: points.slice(0, MAX_BARS) }],
      note,
    });
  }

  return { panels };
}

// ── Helpers ───────────────────────────────────────────────────────────

/** Rule #4 — convert raw value to display number; non-numeric → null. */
function toY(value: unknown, unit?: string): number | null {
  if (value === null || value === undefined) return null;
  const num = Number(value);
  if (!Number.isFinite(num)) return null;
  return toDisplayNumber(num, unit);
}

/** Rule #3 — format X label: ISO dates become readable short forms. */
export function formatXLabel(v: unknown): string {
  if (typeof v !== "string") return String(v ?? "");
  // "2026-06-01T00:00:00Z" -> "01/06"; midnight stays date-only.
  const m = v.match(/^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})/);
  if (m) {
    const [, , month, day, hour, minute] = m;
    const dt = `${day}/${month}`;
    if (hour === "00" && minute === "00") return dt;
    return `${dt} ${hour}:${minute}`;
  }
  // Plain date string like "2026-06-01" -> "01/06".
  const d = v.match(/^(\d{4})-(\d{2})-(\d{2})$/);
  if (d) {
    return `${d[3]}/${d[2]}`;
  }
  return String(v ?? "");
}
