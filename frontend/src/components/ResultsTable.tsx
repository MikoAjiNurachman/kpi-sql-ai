"use client";

import { useCallback, useMemo } from "react";
import { Download, Loader2, AlertCircle, Table as TableIcon } from "lucide-react";
import type { CatalogData, ColumnMeta } from "@/lib/types";
import { buildUnitIndex, unitOf, formatNumber } from "@/lib/units";

interface ResultsTableProps {
  /** Urutan kolom mengikuti `event: meta` dari backend. */
  columns: ColumnMeta[];
  /** Tiap baris adalah array nilai yang urutannya sama dengan `columns`. */
  rows: unknown[][];
  loading: boolean;
  error?: string | null;
  onExportCSV: () => void;
  catalog?: CatalogData | null;
}

export function ResultsTable({ columns, rows, loading, error, onExportCSV, catalog }: ResultsTableProps) {
  const hasData = columns.length > 0 && rows.length > 0;

  // Satuan dan format angka hidup di lib/units.ts, dipakai bersama dengan
  // ResultsChart. Lihat file itu untuk alasan dua kunci id + family.
  const unitByKey = useMemo(() => buildUnitIndex(catalog ?? null), [catalog]);

  const units = useMemo(() => {
    const out: (string | undefined)[] = [];
    for (const col of columns) {
      out.push(unitOf(col, unitByKey));
    }
    return out;
  }, [columns, unitByKey]);

  // Konversi percent (pecahan -> persen) ada di lib/units.ts, HANYA di lapisan
  // tampilan — SQL dan angka mentahnya tidak disentuh supaya tetap bisa
  // dicocokkan satu-satu dengan hasil manual client (gate M2).
  const formatCell = useCallback((value: unknown, colIndex: number): string => {
    if (value === null || value === undefined) return "—";

    if (typeof value === "number") {
      return formatNumber(value, units[colIndex]);
    }

    if (typeof value === "string") {
      // Kolom tanggal datang sebagai string ISO. Bagian jamnya selalu
      // 00:00:00 dan cuma bikin tabel ramai.
      const m = /^(\d{4}-\d{2}-\d{2})T00:00:00/.exec(value);
      if (m) return m[1];
      return value;
    }

    if (typeof value === "boolean") return value ? "ya" : "tidak";
    return String(value);
  }, [units]);

  const isNumeric = useMemo(
    () => columns.map((c) => c.type === "numeric"),
    [columns],
  );

  if (error) {
    return (
      <div className="flex flex-col items-center justify-center px-4 py-10 text-center">
        <AlertCircle className="mb-2 h-5 w-5 text-muted-foreground" />
        <p className="text-sm">Query gagal dijalankan</p>
        <p className="mt-1 max-w-md text-xs text-muted-foreground">{error}</p>
      </div>
    );
  }

  if (!hasData && loading) {
    return (
      <div className="flex items-center justify-center gap-2 px-4 py-10 text-sm text-muted-foreground">
        <Loader2 className="h-4 w-4 animate-spin" />
        Menjalankan…
      </div>
    );
  }

  if (!hasData) {
    return (
      <div className="flex flex-col items-center justify-center px-4 py-10 text-center text-muted-foreground">
        <TableIcon className="mb-2 h-5 w-5" />
        <p className="text-sm">Tidak ada baris yang cocok.</p>
      </div>
    );
  }

  return (
    <div className="flex h-full flex-col">
      <div className="flex items-center justify-between border-b border-input px-3 py-2">
        <p className="text-xs text-muted-foreground">
          {rows.length.toLocaleString("id-ID")} baris
          {loading && " — masih memuat…"}
        </p>
        <button
          onClick={onExportCSV}
          className="inline-flex items-center gap-1.5 rounded-md border border-input px-2 py-1 text-xs text-muted-foreground transition-colors hover:text-foreground"
        >
          <Download className="h-3 w-3" /> CSV
        </button>
      </div>

      <div className="flex-1 overflow-auto">
        <table className="w-full border-collapse text-sm">
          <thead className="sticky top-0 z-10 bg-muted">
            <tr>
              {columns.map((col, i) => (
                <th
                  key={col.name}
                  title={
                    catalog?.metrics?.[col.name]?.label
                      ? `${catalog.metrics[col.name].label} (${col.name})`
                      : col.name
                  }
                  className={`whitespace-nowrap border-b border-input px-3 py-2 text-xs font-medium text-muted-foreground ${
                    isNumeric[i] ? "text-right" : "text-left"
                  }`}
                >
                  {col.name}
                  {units[i] && <span className="ml-1 opacity-50">({units[i]})</span>}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {rows.map((row, r) => (
              <tr key={r} className="transition-colors hover:bg-muted/40">
                {columns.map((col, c) => (
                  <td
                    key={col.name}
                    className={`whitespace-nowrap border-b border-input px-3 py-1.5 ${
                      isNumeric[c] ? "text-right font-mono text-xs" : ""
                    }`}
                  >
                    {formatCell(row[c], c)}
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}
