"use client";

import { useCallback, useEffect, useState } from "react";
import { Moon, Sun } from "lucide-react";

export type Theme = "light" | "dark";

export const THEME_STORAGE_KEY = "kpi-sql-ai-theme";

/**
 * Script anti-kedip. WAJIB jalan sebelum React hydrate.
 *
 * Tanpa ini halaman selalu ter-render terang dulu lalu berkedip jadi gelap
 * setelah JavaScript React jalan — terlihat seperti bug di depan client.
 * Karena itu ini string biasa yang disuntikkan ke <head>, bukan useEffect.
 *
 * Bundel-nya lokal, tanpa request ke CDN — syarat offline tetap terjaga.
 */
export const themeInitScript = `
(function () {
  try {
    var stored = localStorage.getItem('${THEME_STORAGE_KEY}');
    var theme = stored === 'light' || stored === 'dark'
      ? stored
      : (window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light');
    document.documentElement.classList.toggle('dark', theme === 'dark');
    document.documentElement.style.colorScheme = theme;
  } catch (e) {
    /* localStorage diblokir: biarkan default terang, jangan sampai halaman gagal render */
  }
})();
`;

function applyTheme(theme: Theme) {
  document.documentElement.classList.toggle("dark", theme === "dark");
  document.documentElement.style.colorScheme = theme;
  try {
    localStorage.setItem(THEME_STORAGE_KEY, theme);
  } catch {
    // Mode privat / storage diblokir. Tema tetap berubah untuk sesi ini.
  }
}

export function ThemeToggle() {
  // Nilai awal null: server tidak tahu tema klien, dan menebaknya membuat
  // markup server dan klien berbeda (hydration mismatch). Ikon baru dirender
  // setelah mount.
  const [theme, setTheme] = useState<Theme | null>(null);

  useEffect(() => {
    setTheme(document.documentElement.classList.contains("dark") ? "dark" : "light");
  }, []);

  // Ikuti perubahan tema OS, tapi HANYA kalau user belum pernah memilih
  // sendiri. Pilihan eksplisit user tidak boleh ditimpa.
  useEffect(() => {
    const mq = window.matchMedia("(prefers-color-scheme: dark)");
    const onChange = (e: MediaQueryListEvent) => {
      let stored: string | null = null;
      try {
        stored = localStorage.getItem(THEME_STORAGE_KEY);
      } catch {
        stored = null;
      }
      if (stored === "light" || stored === "dark") return;
      const next: Theme = e.matches ? "dark" : "light";
      document.documentElement.classList.toggle("dark", next === "dark");
      document.documentElement.style.colorScheme = next;
      setTheme(next);
    };
    mq.addEventListener("change", onChange);
    return () => mq.removeEventListener("change", onChange);
  }, []);

  const toggle = useCallback(() => {
    setTheme((prev) => {
      const next: Theme = prev === "dark" ? "light" : "dark";
      applyTheme(next);
      return next;
    });
  }, []);

  const isDark = theme === "dark";
  const label = isDark ? "Ganti ke tema terang" : "Ganti ke tema gelap";

  return (
    <button
      type="button"
      onClick={toggle}
      title={label}
      aria-label={label}
      className="inline-flex items-center justify-center w-8 h-8 rounded-md border border-input text-muted-foreground hover:bg-muted hover:text-foreground transition-colors"
    >
      {/* Sebelum mount tema belum diketahui — sisakan kotak kosong seukuran
          ikon supaya header tidak bergeser saat ikon muncul. */}
      {theme === null ? (
        <span className="w-4 h-4" />
      ) : isDark ? (
        <Sun className="w-4 h-4" />
      ) : (
        <Moon className="w-4 h-4" />
      )}
    </button>
  );
}
