"use client";

import { useState } from "react";
import { Copy, Check } from "lucide-react";

interface SqlViewerProps {
  sql: string;
  /** SQL dengan nilai literal (bukan $1/$2). Ini yang ditampilkan & disalin. */
  sqlDisplay?: string;
}

/**
 * Panel SQL. HANYA menampilkan nilai literal — tidak ada toggle.
 *
 * Feedback client 2026-07-29, ditegaskan lagi 2026-07-30: "parameter di query
 * hasil generate ngga perlu di masking exp. $1 dll", dan itu berlaku untuk
 * tombol Salin juga. Versi berparameter TIDAK lagi bisa dilihat dari UI.
 *
 * Yang TIDAK berubah: `sql` berparameter + args tetap yang dikirim ke database
 * (guardrail #8 — nilai filter tidak pernah masuk string SQL yang dieksekusi).
 * Yang hilang cuma cara MELIHAT-nya, bukan cara mengeksekusinya.
 */
// Peringatan SENGAJA tidak ditampilkan di sini. Isinya soal jawaban, bukan
// soal SQL, dan panel ini bisa dilipat — lihat catatan di TurnView (page.tsx).
export function SqlViewer({ sql, sqlDisplay }: SqlViewerProps) {
  const [copied, setCopied] = useState(false);

  // Fallback ke `sql` hanya kalau backend tidak mengirim sql_display sama
  // sekali — praktisnya berarti server lama yang belum di-restart. Kalau $1
  // muncul di layar, ITU penyebabnya, bukan komponen ini.
  const displaySql = sqlDisplay || sql;

  const handleCopy = async () => {
    // Menyalin PERSIS yang terlihat, supaya bisa langsung ditempel ke pgAdmin.
    await navigator.clipboard.writeText(displaySql);
    setCopied(true);
    setTimeout(() => setCopied(false), 2000);
  };

  return (
    <div className="relative flex h-full flex-col">
      <button
        onClick={handleCopy}
        aria-label="Salin query"
        className="absolute right-2 top-2 z-10 inline-flex items-center gap-1.5 rounded-md border border-input bg-background px-2 py-1 text-xs text-muted-foreground transition-colors hover:text-foreground"
      >
        {copied ? (
          <>
            <Check className="h-3 w-3" /> Tersalin
          </>
        ) : (
          <>
            <Copy className="h-3 w-3" /> Salin
          </>
        )}
      </button>


      {/* overflow-x-auto, BUKAN break-all: ekspresi metric panjang-panjang dan
          memutusnya di tengah token membuat SQL tidak bisa dibaca maupun
          diperiksa manual — padahal itu justru gunanya panel ini. */}
      <div className="flex-1 overflow-auto p-3 pr-20">
        <pre className="font-mono text-[13px] leading-relaxed text-foreground">
          {displaySql || <span className="text-muted-foreground">Belum ada query.</span>}
        </pre>
      </div>
    </div>
  );
}
