// Satuan kolom hasil query, dan konversi tampilannya.
//
// Dipakai BERSAMA oleh ResultsTable dan ResultsChart. Dua salinan logika
// satuan berarti tabel dan grafik bisa menampilkan angka berbeda dari baris
// data yang sama — kegagalan yang tidak menimbulkan error apa pun.

import type { CatalogData, ColumnMeta } from "@/lib/types";

/**
 * Indeks satuan dengan DUA kunci, dua-duanya pencocokan PERSIS:
 *   1. ID metric   — nama kolom di query satu-teknologi
 *   2. nama family — nama kolom di query GABUNGAN lintas teknologi
 *
 * Query gabungan menamai kolomnya dengan family (`payload`, `availability`),
 * bukan ID metric, jadi pencarian lewat ID saja membuat kolom persen tampil
 * sebagai 0,99 alih-alih 99,48%.
 *
 * family -> unit aman karena catalog.Load menolak family yang anggotanya
 * bercampur satuan; tanpa aturan itu kunci ini ambigu.
 */
export function buildUnitIndex(catalog: CatalogData | null): Map<string, string> {
  const map = new Map<string, string>();
  for (const m of Object.values(catalog?.metrics ?? {})) {
    if (!m.unit) continue;
    map.set(m.id, m.unit);
    if (m.family) map.set(m.family, m.unit);
  }
  return map;
}

/**
 * Satuan satu kolom. `col.unit` dari backend menang; catalog jadi cadangan.
 *
 * Pencocokan SENGAJA exact. Kolom `num_cssr`/`denum_cssr` (dari expose_parts)
 * adalah cacahan mentah, BUKAN persen — pencocokan longgar seperti startsWith
 * akan mengalikannya 100 dan menampilkan angka yang salah total.
 */
export function unitOf(col: ColumnMeta, index: Map<string, string>): string | undefined {
  return col.unit || index.get(col.name);
}

/** Nilai siap tampil: `percent` disimpan sebagai pecahan, jadi dikali 100. */
export function toDisplayNumber(value: number, unit?: string): number {
  return unit === "percent" ? value * 100 : value;
}

/** Angka siap tampil dalam locale id-ID, lengkap dengan tanda %. */
export function formatNumber(value: number, unit?: string): string {
  if (unit === "percent") {
    return (
      toDisplayNumber(value, unit).toLocaleString("id-ID", {
        minimumFractionDigits: 2,
        maximumFractionDigits: 2,
      }) + "%"
    );
  }
  if (Number.isInteger(value)) return value.toLocaleString("id-ID");
  return value.toLocaleString("id-ID", { maximumFractionDigits: 4 });
}