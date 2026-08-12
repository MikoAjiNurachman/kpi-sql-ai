import type { Metadata } from "next";
import "./globals.css";
import { themeInitScript } from "@/components/ThemeToggle";

export const metadata: Metadata = {
  title: "Tanya Data",
  description: "Tulis pertanyaan dengan bahasa biasa, periksa query-nya, jalankan.",
};

export default function RootLayout({
  children,
}: {
  children: React.ReactNode;
}) {
  return (
    // suppressHydrationWarning: script di bawah menambah class `dark` ke <html>
    // sebelum React hydrate, jadi markup server dan klien memang beda di sini.
    // Itu disengaja — tanpanya halaman berkedip terang dulu.
    <html lang="id" suppressHydrationWarning>
      <head>
        <script dangerouslySetInnerHTML={{ __html: themeInitScript }} />
      </head>
      <body className="min-h-screen bg-background font-sans antialiased">
        {children}
      </body>
    </html>
  );
}
