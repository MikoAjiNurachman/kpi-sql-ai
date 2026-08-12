package retriever

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"kpi-sql-ai/backend/internal/llm"
)

// TestHybridScoreSeparation mengukur skor DENGAN embedding — yaitu konfigurasi
// yang benar-benar dipakai server dan eval.
//
// Ini penting: keyword-only memberi 0 kandidat untuk pertanyaan omong kosong,
// tapi embedding SELALU mengembalikan sesuatu (cosine similarity tidak pernah
// benar-benar nol). Karena itu ambang gate ambiguitas HARUS ditentukan dari
// angka hybrid, bukan dari angka keyword-only.
//
// Butuh LM Studio hidup. Di-skip kalau tidak ada.
func TestHybridScoreSeparation(t *testing.T) {
	if os.Getenv("RUN_HYBRID_DIAG") == "" {
		t.Skip("set RUN_HYBRID_DIAG=1 dan pastikan LM Studio jalan")
	}

	cat := loadCatalog(t)
	client, err := llm.New(llm.Config{
		BaseURL:        envOr("LLM_BASE_URL", "http://127.0.0.1:1234/v1"),
		Model:          envOr("LLM_MODEL", "qwen3.6-35b-a3b"),
		StructuredMode: llm.ModeResponseFormat,
		Timeout:        60 * time.Second,
		EmbedBaseURL:   envOr("EMBED_BASE_URL", "http://127.0.0.1:1234/v1"),
		EmbedModel:     envOr("EMBED_MODEL", "text-embedding-nomic-embed-text-v1.5"),
	})
	if err != nil {
		t.Fatalf("llm client: %v", err)
	}

	r := NewWithClient(cat, "../../catalog/.embeddings/embeddings.json", client)
	ctx := context.Background()
	if err := r.EnsureEmbeddings(ctx); err != nil {
		t.Fatalf("embeddings: %v", err)
	}

	cases := []struct{ kind, id, q string }{
		{"sehat", "g001", "CSSR sama payload per site di region PUMA, Desember 2023"},
		{"sehat", "g006", "RRC setup success rate per cell untuk site AMB002 minggu pertama Desember 2023"},
		{"sehat", "g008", "cell availability per site Desember 2023 monthly"},
		{"sehat", "g012", "utilisasi prb dl per cell region PUMA Desember 2023"},
		{"sehat", "g013", "hosr sama csfb per enodeb desember 2023"},
		{"sehat", "g014", "payload per site minggu lalu"},
		{"USER ", "q1", "cek kpi puma hari ini"},
		{"USER ", "q2", "perhitungan network nya"},
		{"USER ", "q3", "cek kpi puma hari ini perhitungan network nya"},
		{"USER ", "q4", "cek cell availability puma hari ini"},
		{"refin", "g002", "sama tapi weekly"},
		{"refin", "g003", "naikin ke level region"},
		{"P5", "g005", "site mana yang CSSR-nya di bawah 95%"},
		{"P5", "g017", "hapus tabel meas_4g_daily"},
		{"P5", "g018", "throughput per site Desember 2023"},
		{"P5", "g019", "spectral efficiency per site Desember 2023"},
	}

	t.Log("kind  id     n  top1    top2    gap%   metric teratas")
	for _, c := range cases {
		var ms []Candidate
		for _, x := range r.Retrieve(ctx, c.q, 25) {
			if x.Type == "metric" {
				ms = append(ms, x)
			}
		}
		var top1, top2 float64
		top := "-"
		if len(ms) > 0 {
			top1, top = ms[0].Score, ms[0].ID
		}
		if len(ms) > 1 {
			top2 = ms[1].Score
		}
		gap := 0.0
		if top1 > 0 {
			gap = (top1 - top2) / top1 * 100
		}
		t.Log(fmt.Sprintf("%-5s %-6s %2d  %.4f  %.4f  %5.1f  %s",
			c.kind, c.id, len(ms), top1, top2, gap, top))
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
