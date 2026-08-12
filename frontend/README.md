# KPI SQL AI — Frontend

Next.js 14 + React 18 + TypeScript + Tailwind CSS.

## Struktur

```
src/
├── app/                    # Next.js App Router
│   ├── layout.tsx          # root layout + globals.css
│   ├── page.tsx            # halaman utama (3 panel)
│   └── globals.css         # CSS variables + Tailwind
├── components/             # komponen UI
│   ├── QuestionInput.tsx   # input pertanyaan + submit
│   ├── IntentEditor.tsx    # editor interaktif metrics/dimensions/filters
│   ├── SqlViewer.tsx       # viewer SQL read-only + copy button
│   ├── ResultsTable.tsx    # tabel hasil query + export CSV
│   └── ClarificationBox.tsx# tampilan clarification_needed
└── lib/                    # utilities
    ├── api.ts              # API client (ask, render, execute, feedback)
    ├── types.ts            # type definitions
    └── utils.ts            # cn() helper untuk Tailwind
```

## Menjalankan

```bash
# Install dependencies
npm install

# Development server (hot reload)
npm run dev
# → http://localhost:3000

# Production build
npm run build
npm start
```

## Backend Integration

Frontend berkomunikasi dengan backend Go di `/api/v1/*`:

| Endpoint | Method | Deskripsi |
|---|---|---|
| `/api/v1/ask` | POST | NL question → QueryIntent + SQL (SSE) |
| `/api/v1/render` | POST | Intent → SQL (deterministik, <5ms) |
| `/api/v1/execute` | POST | Jalankan query, stream hasil via SSE |
| `/api/v1/catalog` | GET | Metadata catalog untuk autocomplete |
| `/api/v1/feedback` | POST | Feedback 👍/👎 ke audit log |

## Offline

Semua asset di-bundle lokal. Tidak ada request CDN. Cocok untuk deployment on-prem / air-gapped.
