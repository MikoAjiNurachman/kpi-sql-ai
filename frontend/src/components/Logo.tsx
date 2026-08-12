/**
 * Lambang aplikasi: gelembung percakapan berisi tiga baris hasil.
 *
 * Bacaannya sengaja: satu pertanyaan (gelembung) menghasilkan baris data.
 * Sisi kanan-bawah gelembung dipotong menjadi ekor, jadi bentuknya tetap
 * terbaca pada ukuran favicon 16 px.
 *
 * Monokrom lewat `currentColor` — satu berkas melayani tema terang dan gelap.
 * Tidak ada gradient, tidak ada aset eksternal: syarat offline tetap terjaga
 * dan tidak ada dua versi gambar yang bisa saling melenceng.
 */
export function Logo({ className = "h-5 w-5" }: { className?: string }) {
  return (
    <svg
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={1.75}
      strokeLinecap="round"
      strokeLinejoin="round"
      className={className}
      aria-hidden="true"
    >
      <path d="M20 4H4a1.5 1.5 0 0 0-1.5 1.5v9A1.5 1.5 0 0 0 4 16h3v3.5L11 16h9a1.5 1.5 0 0 0 1.5-1.5v-9A1.5 1.5 0 0 0 20 4Z" />
      <path d="M6.75 8.25h10.5" />
      <path d="M6.75 11.25h7" />
    </svg>
  );
}
