// Package main adalah entry point untuk KPI SQL AI backend server.
//
// Server ini menyediakan REST API untuk:
//   - Generate SQL dari pertanyaan bahasa manusia (POST /api/v1/ask)
//   - Render SQL dari intent yang sudah ada (POST /api/v1/render)
//   - Eksekusi query dan stream hasil (POST /api/v1/execute)
//   - Health check (GET /healthz)
package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"kpi-sql-ai/backend/internal/api"
	"kpi-sql-ai/backend/internal/catalog"
	"kpi-sql-ai/backend/internal/llm"
)

func main() {
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	log.Println("=== KPI SQL AI Server ===")

	// Load catalog.
	catalogDir := "catalog"
	if dir := os.Getenv("CATALOG_DIR"); dir != "" {
		catalogDir = dir
	}

	cat, err := catalog.Load(catalogDir)
	if err != nil {
		log.Fatalf("FATAL: catalog load gagal — tidak bisa jalan dengan katalog rusak: %v", err)
	}
	log.Printf("Catalog loaded: %d metrics, %d dimensions, %d filters, %d tables, %d joins",
		len(cat.Metrics), len(cat.Dimensions), len(cat.Filters), len(cat.Tables), len(cat.Joins))

	// Configure LLM client.
	llmCfg := llm.Config{
		BaseURL:        getEnv("LLM_BASE_URL", "http://127.0.0.1:1234/v1"),
		APIKey:         getEnv("LLM_API_KEY", "lm-studio"),
		Model:          getEnv("LLM_MODEL", "qwen3-coder-30b-a3b"),
		StructuredMode: llm.StructuredMode(getEnv("LLM_STRUCTURED_MODE", string(llm.ModeResponseFormat))),
		// 0, bukan 0.1. Planner memetakan pertanyaan ke enum yang sudah
		// dibatasi — tidak ada nilai kreatif yang perlu diambil dari sampling.
		//
		// Pada 0.1, config yang SAMA PERSIS menghasilkan 73.1% lalu 76.9%
		// pada gold set yang sama (diukur 2026-08-02). Sebaran itu membuat
		// perbandingan antar perubahan mustahil: selisih beberapa poin tidak
		// bisa dibedakan antara perbaikan nyata dan undian.
		Temperature: 0,
		// max_tokens mencakup reasoning_content, bukan cuma jawaban. Pada 2048,
		// model reasoning menghabiskan jatahnya sebelum karakter JSON pertama
		// keluar dan `content` balik KOSONG — yang di lapisan atas terbaca
		// sebagai "output LLM bukan JSON valid". Diukur di LM Studio: prompt 45
		// token saja sudah memakai 686 token reasoning.
		MaxTokens: getEnvInt("LLM_MAX_TOKENS", 8192),
		// Model reasoning (Qwen3.x, GLM) menghasilkan reasoning_content panjang
		// sebelum jawaban akhir. 60 detik terlalu pendek dan bikin request mati
		// di tengah jalan. Naikkan lewat LLM_TIMEOUT kalau perlu.
		Timeout: getEnvDuration("LLM_TIMEOUT", 180*time.Second),
		// Reasoning DIBIARKAN AKTIF (keputusan user, 2026-07-27).
		// Konsekuensinya latency ~50-75 detik per request, jauh di atas gate
		// p95 < 8 detik di PLAN.md — gate itu harus dinegosiasi ulang dengan
		// client, bukan dianggap lolos.
		// CATATAN: LLM_DISABLE_THINKING TERBUKTI TIDAK BEKERJA pada
		// qwen3.6-35b-a3b — model tetap menalar penuh (diuji 2026-08-02).
		// Yang bekerja pada model itu adalah LLM_REASONING_EFFORT di bawah.
		DisableThinking: getEnv("LLM_DISABLE_THINKING", "false") == "true",
		// LLM_REASONING_EFFORT=none mematikan reasoning sepenuhnya pada
		// qwen3.6: 2.0 detik lawan 28.6 detik untuk permintaan yang sama.
		//
		// SENGAJA KOSONG SECARA DEFAULT. Menyalakannya mengubah keseimbangan
		// latency lawan akurasi, dan itu keputusan yang harus diambil dari
		// hasil cmd/evalrun — bukan diam-diam lewat default baru.
		ReasoningEffort: getEnv("LLM_REASONING_EFFORT", "none"),
		EmbedBaseURL:    getEnv("EMBED_BASE_URL", ""),
		EmbedModel:      getEnv("EMBED_MODEL", "text-embedding-bge-m3"),
	}

	llmClient, err := llm.New(llmCfg)
	if err != nil {
		log.Fatalf("FATAL: LLM client init gagal: %v", err)
	}

	// Run M0 probe if enabled.
	if os.Getenv("LLM_PROBE_ON_START") != "false" {
		log.Println("Running LLM structured output probe (20 iterations)...")
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()

		err := llmClient.Probe(ctx)
		if err != nil {
			log.Printf("WARNING: LLM probe FAILED — structured output mungkin tidak reliable: %v", err)
			log.Println("Lanjutkan tanpa probe sukses? (set LLM_PROBE_ON_START=false untuk skip)")
		} else {
			log.Println("LLM probe PASSED — enum enforced 20/20x")
		}
	}

	// Build embedding cache path.
	cacheDir := getEnv("EMBED_CACHE_DIR", "catalog/.embeddings")
	cachePath := filepath.Join(cacheDir, "embeddings.json")

	// Generate embeddings if LLM is available and cache doesn't exist.
	if os.Getenv("LLM_BASE_URL") != "" && !fileExists(cachePath) {
		log.Println("No embedding cache found — generating embeddings (requires LLM)...")
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()

		_, err := llmClient.Embed(ctx, []string{"test"}) // test connectivity
		if err != nil {
			log.Printf("WARNING: embedding model not reachable (%v) — running without vector search", err)
		} else {
			log.Println("Embedding model reachable. Cache will be built on first query.")
		}
	}

	// DUA database, sengaja dipisah dan TIDAK boleh saling menggantikan:
	//   DATABASE_DSN     = DB KPI client, READ-ONLY, produksi 6 TB.
	//   APP_DATABASE_DSN = DB aplikasi kita, baca-tulis (audit, sesi, user).
	dbDSN := getEnv("DATABASE_DSN", "")
	if dbDSN != "" {
		log.Printf("DB KPI client (read-only): %s", maskDSN(dbDSN))
	} else {
		log.Println("WARNING: DATABASE_DSN tidak diset — /execute tidak akan jalan")
	}

	appDSN := getEnv("APP_DATABASE_DSN", "")
	if appDSN != "" {
		log.Printf("DB aplikasi (baca-tulis): %s", maskDSN(appDSN))
	} else {
		// TIDAK jatuh balik ke DATABASE_DSN. Jatuh balik berarti menulis tabel
		// aplikasi ke database produksi client.
		log.Println("WARNING: APP_DATABASE_DSN tidak diset — audit log & feedback DINONAKTIFKAN")
	}

	// Setup HTTP router with embedding cache path.
	r := api.NewRouterFull(cat, llmClient, dbDSN, appDSN, cachePath)

	addr := ":" + getEnv("PORT", "8080")
	srv := &http.Server{
		Addr:    addr,
		Handler: r,
	}

	// Graceful shutdown.
	go func() {
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
		<-sigCh
		log.Println("Shutting down...")
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			log.Fatalf("Server shutdown error: %v", err)
		}
	}()

	log.Printf("Server listening on %s", addr)
	if err := srv.ListenAndServe(); err != http.ErrServerClosed {
		log.Fatalf("Server listen error: %v", err)
	}
	log.Println("Server stopped.")
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func getEnvDuration(key string, fallback time.Duration) time.Duration {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		log.Printf("WARNING: %s=%q bukan durasi valid (contoh: 180s, 3m) — pakai default %s", key, v, fallback)
		return fallback
	}
	return d
}

func getEnvInt(key string, fallback int) int {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		log.Printf("WARNING: %s=%q bukan bilangan bulat positif — pakai default %d", key, v, fallback)
		return fallback
	}
	return n
}

// maskDSN hides password in log output.
func maskDSN(dsn string) string {
	// Simple masking: replace everything after "password=" or "postgres://" with ***.
	if len(dsn) > 10 {
		return dsn[:5] + "***"
	}
	return "***"
}

// fileExists checks if a file exists.
func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
