/** @type {import('next').NextConfig} */

// Backend Go berjalan di proses terpisah (default :8080). Frontend memanggil
// path relatif "/api/v1/*", jadi Next HARUS mem-proxy ke backend — tanpa ini
// request nyangkut di server Next dan balik 404.
//
// Proxy (bukan fetch lintas origin) dipilih supaya:
//   - tidak perlu CORS di backend
//   - URL backend tidak ikut ter-bundle ke kode browser
//   - deployment on-prem cukup mengubah satu env var
const BACKEND_URL = process.env.BACKEND_URL || "http://localhost:8080";

const nextConfig = {
  // Offline: no external requests during build/runtime
  poweredByHeader: false,
  compress: true,

  experimental: {
    // Proxy rewrite Next memutus koneksi setelah 30 detik secara default.
    // POST /api/v1/ask memakai 50-130 detik dengan model reasoning, jadi
    // SETIAP pertanyaan mati di 30 detik dengan gejala yang menyesatkan:
    // backend mencatat "context canceled" (klien yang memutus, bukan server)
    // lalu membalas 503, sementara di browser terlihat seperti backend error.
    //
    // Disamakan dengan batas backend: LLM_TIMEOUT (300s) + margin 30s.
    // Kalau LLM_TIMEOUT diubah, ubah juga angka ini.
    proxyTimeout: 330_000,
  },

  async rewrites() {
    return [
      {
        source: "/api/v1/:path*",
        destination: `${BACKEND_URL}/api/v1/:path*`,
      },
      {
        source: "/healthz",
        destination: `${BACKEND_URL}/healthz`,
      },
    ];
  },
};

module.exports = nextConfig;
