"use client";

import { useMemo, useState } from "react";
import { Check, Search, X } from "lucide-react";
import type { CatalogData } from "@/lib/types";

interface ClarificationBoxProps {
  message: string;
  suggestions?: string[];
  catalog?: CatalogData | null;
  /** Dipanggil dengan metric ID yang dipilih. Tidak diberikan = giliran lama, hanya dibaca. */
  onApply?: (metricIds: string[]) => void;
}

/**
 * Ditampilkan saat sistem memilih BERTANYA daripada menebak.
 *
 * Sengaja tidak memakai warna peringatan atau ikon error: ini bukan kegagalan,
 * ini jawaban yang benar untuk pertanyaan yang belum bisa dipetakan. Kalau
 * tampilannya seperti error, user belajar menghindarinya — padahal justru ini
 * yang membedakannya dari sistem yang asal menjawab.
 *
 * Pemilih metric ada di sini karena tanpa itu user terjebak: mengetik jawaban
 * seperti "semua metric" tidak menaikkan skor retrieval sama sekali, jadi
 * sistem bertanya lagi dengan pertanyaan yang sama persis.
 */
export function ClarificationBox({ message, suggestions, catalog, onApply }: ClarificationBoxProps) {
  const [picked, setPicked] = useState<string[]>([]);
  const [search, setSearch] = useState("");

  // Dikelompokkan per kategori supaya 15 metric terbaca sebagai daftar
  // bermakna, bukan sekadar dinding chip.
  const byCategory = useMemo(() => {
    const q = search.trim().toLowerCase();
    const groups = new Map<string, { id: string; label: string }[]>();

    for (const m of Object.values(catalog?.metrics ?? {})) {
      // Dicocokkan ke ID, label, DAN alias. Alias itu yang dipakai user saat
      // mengetik ("prb ul", "rrc user"), dan tanpa itu pencarian hanya berguna
      // bagi yang sudah hafal ID katalog.
      if (q) {
        const hay = [m.id, m.label ?? "", ...(m.aliases ?? [])].join(" ").toLowerCase();
        if (!hay.includes(q)) continue;
      }
      const cat = m.category || "lainnya";
      if (!groups.has(cat)) groups.set(cat, []);
      groups.get(cat)!.push({ id: m.id, label: m.label || m.id });
    }

    for (const list of groups.values()) list.sort((a, b) => a.label.localeCompare(b.label));
    return [...groups.entries()].sort(([a], [b]) => a.localeCompare(b));
  }, [catalog, search]);

  // ID yang SEDANG TERLIHAT — bukan seluruh katalog.
  //
  // "Pilih semua" saat pencarian aktif harus berarti "semua yang cocok dengan
  // pencarian ini". Kalau ia diam-diam memilih 65 metric padahal layar cuma
  // menampilkan 3, user mengirim permintaan yang sama sekali berbeda dari yang
  // ia lihat.
  const visibleIds = useMemo(
    () => byCategory.flatMap(([, list]) => list.map((m) => m.id)),
    [byCategory],
  );

  // Terpilih yang ikut tersembunyi oleh pencarian tetap dihitung dan tetap
  // dikirim — mempersempit pencarian tidak boleh diam-diam membatalkan pilihan.
  const allVisiblePicked =
    visibleIds.length > 0 && visibleIds.every((id) => picked.includes(id));

  const toggle = (id: string) =>
    setPicked((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]));

  // Berdasarkan isi KATALOG, bukan hasil pencarian. Kalau memakai hasil
  // pencarian, mengetik kata yang tidak cocok akan menyembunyikan seluruh
  // pemilih — termasuk kotak pencariannya sendiri — dan user terkunci tanpa
  // cara menghapus kata itu.
  const interactive = !!onApply && Object.keys(catalog?.metrics ?? {}).length > 0;

  return (
    <div className="space-y-3">
      <p className="text-sm leading-relaxed">{message}</p>

      {/* Saran teratas tetap ditampilkan sebagai jalan pintas satu klik. */}
      {suggestions && suggestions.length > 0 && onApply && (
        <div className="flex flex-wrap items-center gap-1.5">
          <span className="text-xs text-muted-foreground">Cepat:</span>
          {suggestions.map((s) => (
            <button
              key={s}
              type="button"
              onClick={() => onApply([s])}
              className="rounded-full border border-input px-2.5 py-1 font-mono text-xs text-muted-foreground transition-colors hover:border-foreground/30 hover:text-foreground"
            >
              {s}
            </button>
          ))}
        </div>
      )}

      {interactive && (
        <div className="rounded-xl border border-input">
          <div className="flex items-center justify-between border-b border-input px-3 py-2">
            <span className="text-xs text-muted-foreground">
              {picked.length > 0 ? `${picked.length} dipilih` : "Atau pilih sendiri"}
            </span>
            <div className="flex items-center gap-1.5">
              <button
                type="button"
                onClick={() =>
                  setPicked((prev) =>
                    allVisiblePicked
                      ? prev.filter((id) => !visibleIds.includes(id))
                      : [...new Set([...prev, ...visibleIds])],
                  )
                }
                disabled={visibleIds.length === 0}
                className="rounded-md border border-input px-2 py-1 text-xs text-muted-foreground transition-colors hover:text-foreground disabled:opacity-40"
              >
                {allVisiblePicked ? "Kosongkan" : `Pilih semua (${visibleIds.length})`}
              </button>
              <button
                type="button"
                disabled={picked.length === 0}
                onClick={() => onApply!(picked)}
                className="rounded-md bg-foreground px-2.5 py-1 text-xs font-medium text-background transition-opacity disabled:opacity-30"
              >
                Terapkan
              </button>
            </div>
          </div>

          {/* Pencarian ada DI LUAR area scroll supaya tidak ikut tergulung
              hilang begitu daftarnya panjang — 65 metric tidak muat di layar. */}
          <div className="border-b border-input px-3 py-2">
            <div className="flex items-center gap-2">
              <Search className="h-3.5 w-3.5 shrink-0 text-muted-foreground/70" />
              <input
                type="text"
                value={search}
                onChange={(e) => setSearch(e.target.value)}
                placeholder="Cari metric — nama, ID, atau istilah lain"
                className="w-full bg-transparent text-xs text-foreground placeholder:text-muted-foreground/60 focus:outline-none"
              />
              {search && (
                <button
                  type="button"
                  onClick={() => setSearch("")}
                  aria-label="Hapus pencarian"
                  className="shrink-0 text-muted-foreground/70 transition-colors hover:text-foreground"
                >
                  <X className="h-3.5 w-3.5" />
                </button>
              )}
            </div>
          </div>

          <div className="max-h-56 space-y-3 overflow-auto p-3">
            {visibleIds.length === 0 && (
              <p className="text-xs text-muted-foreground">
                Tidak ada metric yang cocok dengan “{search}”.
              </p>
            )}
            {byCategory.map(([category, list]) => (
              <div key={category}>
                <p className="mb-1.5 text-[11px] uppercase tracking-wide text-muted-foreground/70">
                  {category}
                </p>
                <div className="flex flex-wrap gap-1.5">
                  {list.map((m) => {
                    const on = picked.includes(m.id);
                    return (
                      <button
                        key={m.id}
                        type="button"
                        onClick={() => toggle(m.id)}
                        title={m.id}
                        className={`inline-flex items-center gap-1 rounded-full border px-2.5 py-1 text-xs transition-colors ${
                          on
                            ? "border-foreground/30 bg-muted text-foreground"
                            : "border-input text-muted-foreground hover:border-foreground/25 hover:text-foreground"
                        }`}
                      >
                        {on && <Check className="h-3 w-3" />}
                        {m.label}
                      </button>
                    );
                  })}
                </div>
              </div>
            ))}
          </div>
        </div>
      )}
    </div>
  );
}
