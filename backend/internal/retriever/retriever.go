// Package retriever melakukan hybrid retrieval: keyword matching + embedding cosine similarity.
//
// Digunakan oleh planner untuk mencari kandidat metric, dimensi, dan filter
// dari pertanyaan bahasa manusia. Hasil retrieval dipakai untuk membangun
// JSON Schema dinamis (enum) yang mencegah LLM hallucinate metric ID.
package retriever

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"kpi-sql-ai/backend/internal/catalog"
)

// Candidate represents a retrieved catalog item with its relevance score.
type Candidate struct {
	ID    string  `json:"id"`
	Label string  `json:"label"`
	Score float64 `json:"score"`
	Type  string  // "metric", "dimension", "filter"
}

// Retriever performs hybrid keyword + embedding retrieval against the catalog.
type Retriever struct {
	cat        *catalog.Catalog
	client     EmbeddingClient // boleh nil -> retrieval keyword-only
	embeddings map[string][]float32
	textIndex  map[string]string // ID -> teks yang di-embed
	// itemTypes: ID -> SEMUA tipe yang memakai ID itu. Slice, bukan string
	// tunggal — lihat catatan di BuildTextIndex soal ID kembar.
	itemTypes  map[string][]string
	orderedIDs []string // urutan stabil, dipakai saat batch embedding
	cachePath  string

	mu           sync.RWMutex
	hasEmbedding bool
}

// New creates a new Retriever tanpa embedding client (keyword-only).
func New(cat *catalog.Catalog, cachePath string) *Retriever {
	return NewWithClient(cat, cachePath, nil)
}

// NewWithClient creates a Retriever yang bisa memakai embedding.
func NewWithClient(cat *catalog.Catalog, cachePath string, client EmbeddingClient) *Retriever {
	r := &Retriever{
		cat:        cat,
		client:     client,
		embeddings: make(map[string][]float32),
		textIndex:  make(map[string]string),
		itemTypes:  make(map[string][]string),
		cachePath:  cachePath,
	}

	r.BuildTextIndex()

	// Alasannya ikut dicetak. "cache belum ada" dan "cache basi karena catalog
	// berubah" ditangani sama (bangun ulang), tapi artinya jauh berbeda saat
	// membaca log produksi.
	if err := r.loadCache(); err != nil {
		log.Printf("[retriever] cache embedding di %s tidak dipakai (%v) — retrieval keyword-only sampai cache dibangun ulang", cachePath, err)
	}

	return r
}

// BuildTextIndex builds the text index for all catalog items (label + aliases).
//
// orderedIDs dibangun sekali dan dipakai untuk SEMUA operasi batch — lihat
// catatan di BuildEmbeddings soal kenapa urutan itu kritis.
func (r *Retriever) BuildTextIndex() {
	r.textIndex = make(map[string]string)
	r.itemTypes = make(map[string][]string)
	r.orderedIDs = nil

	// SATU ID BISA DIPAKAI LEBIH DARI SATU TIPE. `region`, `cell`, dan — sejak
	// 2026-07-30 — `band`, `sector`, `vendor`, `subnetwork_name` ada sebagai
	// dimensi DAN filter.
	//
	// Versi sebelumnya menimpa: `r.itemType[id] = itemType`. Karena filter
	// dimuat paling akhir, setiap ID kembar selalu berakhir bertipe "filter",
	// jadi jalur embedding TIDAK PERNAH bisa mengembalikan dimensinya. Efeknya
	// halus tapi sistematis: di Retrieve, skor digabung per pasangan (ID, Type),
	// sehingga entri dimensi selalu punya EmbeddingScore = 0 dan karenanya tidak
	// pernah kena boost cross-method 1.3x — kalah peringkat dari item yang
	// kebetulan ID-nya tidak kembar. Keyword-nya tetap ketemu, jadi tidak ada
	// error yang muncul; yang terjadi cuma peringkat yang diam-diam salah.
	//
	// ID kembar juga tidak boleh masuk orderedIDs dua kali — dulu begitu, dan
	// teks yang sama di-embed dua kali tiap kali cache dibangun.
	add := func(id, itemType, text string) {
		if _, kembar := r.textIndex[id]; kembar {
			// Teks digabung supaya satu vektor mewakili gabungan alias dimensi
			// dan filter. Urutannya deterministik: metric -> dimensi -> filter.
			r.textIndex[id] += " " + text
			r.itemTypes[id] = append(r.itemTypes[id], itemType)
			return
		}
		r.textIndex[id] = text
		r.itemTypes[id] = []string{itemType}
		r.orderedIDs = append(r.orderedIDs, id)
	}

	for id, m := range r.cat.Metrics {
		text := m.Label + " " + strings.Join(m.Aliases, " ")
		if len(m.AliasGen) > 0 {
			text += " " + strings.Join(m.AliasGen, " ")
		}
		add(id, "metric", text)
	}
	for id, d := range r.cat.Dimensions {
		add(id, "dimension", d.Label+" "+strings.Join(d.Aliases, " "))
	}
	for id, f := range r.cat.Filters {
		add(id, "filter", f.Label+" "+strings.Join(f.Aliases, " "))
	}

	sort.Strings(r.orderedIDs)
	log.Printf("[retriever] text index: %d item", len(r.textIndex))
}

// BuildEmbeddings generates embeddings for all catalog items.
//
// BUG YANG DIPERBAIKI: versi sebelumnya membangun daftar teks dengan
// `for _, text := range r.textIndex` lalu memetakan hasilnya kembali dengan
// `for id := range r.textIndex` — DUA iterasi map terpisah. Urutan iterasi map
// di Go diacak, jadi vektor hasil embedding dipasangkan ke item yang salah.
// Retrieval tetap "jalan" tanpa error, hanya hasilnya ngawur dan sulit
// dilacak. Sekarang urutannya dikunci lewat orderedIDs.
func (r *Retriever) BuildEmbeddings(ctx context.Context, client EmbeddingClient) error {
	if client == nil {
		return fmt.Errorf("embedding client nil")
	}
	if len(r.orderedIDs) == 0 {
		r.BuildTextIndex()
	}

	items := make([]string, len(r.orderedIDs))
	for i, id := range r.orderedIDs {
		items[i] = r.textIndex[id]
	}

	log.Printf("[retriever] membuat %d embedding...", len(items))

	vectors, err := client.Embed(ctx, items)
	if err != nil {
		return fmt.Errorf("generate embedding: %w", err)
	}
	if len(vectors) != len(items) {
		return fmt.Errorf("jumlah vektor (%d) tidak sama dengan jumlah item (%d)", len(vectors), len(items))
	}

	r.mu.Lock()
	for i, id := range r.orderedIDs {
		r.embeddings[id] = vectors[i]
	}
	r.hasEmbedding = true
	r.mu.Unlock()

	if err := r.saveCache(); err != nil {
		log.Printf("[retriever] WARNING: gagal menyimpan cache: %v", err)
	}

	log.Printf("[retriever] %d embedding dibuat dan di-cache", len(r.embeddings))
	return nil
}

// EnsureEmbeddings membangun embedding kalau belum ada. Aman dipanggil berkali-kali.
func (r *Retriever) EnsureEmbeddings(ctx context.Context) error {
	r.mu.RLock()
	ready := r.hasEmbedding
	r.mu.RUnlock()
	if ready || r.client == nil {
		return nil
	}
	return r.BuildEmbeddings(ctx, r.client)
}

// Retrieve performs hybrid retrieval and returns top-k candidates.
func (r *Retriever) Retrieve(ctx context.Context, question string, maxResults int) []Candidate {
	var results []resultsEntry

	// 1. Keyword matching — token overlap.
	metricCandidates := r.keywordSearchMetrics(question, maxResults)
	dimCandidates := r.keywordSearchDimensions(question, maxResults/2)
	filterCandidates := r.keywordSearchFilters(question, maxResults/2)

	for _, c := range metricCandidates {
		results = append(results, resultsEntry{ID: c.ID, Type: "metric", KeywordScore: c.Score})
	}
	for _, c := range dimCandidates {
		results = append(results, resultsEntry{ID: c.ID, Type: "dimension", KeywordScore: c.Score})
	}
	for _, c := range filterCandidates {
		results = append(results, resultsEntry{ID: c.ID, Type: "filter", KeywordScore: c.Score})
	}

	// 2. Embedding similarity (if available).
	if r.hasEmbedding {
		for _, c := range r.embeddingSearch(ctx, question, maxResults*2) {
			found := false
			for i := range results {
				if results[i].ID == c.ID && results[i].Type == c.Type {
					results[i].EmbeddingScore = c.Score
					found = true
					break
				}
			}
			if !found {
				results = append(results, resultsEntry{ID: c.ID, Type: c.Type, EmbeddingScore: c.Score})
			}
		}
	}

	// 3. Merge scores and sort.
	var final []Candidate
	for _, entry := range results {
		// Hybrid score: keyword (60%) + embedding (40%).
		hybridScore := entry.KeywordScore*0.6 + entry.EmbeddingScore*0.4

		// Boost if both methods found it.
		if entry.KeywordScore > 0 && entry.EmbeddingScore > 0 {
			hybridScore *= 1.3 // boost cross-method matches
		}

		final = append(final, Candidate{
			ID:    entry.ID,
			Label: r.getLabel(entry.Type, entry.ID),
			Score: hybridScore,
			Type:  entry.Type,
		})
	}

	sortByScoreDesc(final)

	if len(final) > maxResults {
		return final[:maxResults]
	}

	return final
}

// resultsEntry is an intermediate representation for merging keyword + embedding results.
type resultsEntry struct {
	ID             string
	Type           string
	KeywordScore   float64
	EmbeddingScore float64
}

func (r *Retriever) getLabel(itemType, id string) string {
	switch itemType {
	case "metric":
		if m, ok := r.cat.MetricByID(id); ok {
			return m.Label
		}
	case "dimension":
		if d, ok := r.cat.DimensionByID(id); ok {
			return d.Label
		}
	case "filter":
		if f, ok := r.cat.FilterByID(id); ok {
			return f.Label
		}
	}
	return id
}

// keywordSearchMetrics searches metrics by token overlap with the question.
func (r *Retriever) keywordSearchMetrics(question string, limit int) []Candidate {
	questionTokens := tokenize(question)
	var candidates []Candidate

	for id, m := range r.cat.Metrics {
		score := 0.0

		// Check label match.
		if s := scoreTokenOverlap(questionTokens, tokenize(m.Label)); s > score {
			score = s * 2
		}

		// Check aliases match (including generated).
		allAliases := append(m.Aliases, m.AliasGen...)
		for _, alias := range allAliases {
			if s := scoreTokenOverlap(questionTokens, tokenize(alias)); s > score {
				score = s * 1.5
			}
		}

		// Check ID match (exact or partial).
		lowerQ := strings.ToLower(question)
		lowerID := strings.ToLower(id)
		if strings.Contains(lowerQ, lowerID) {
			score += 3.0
		}

		// Partial alias match (e.g., "cssr" matches "call setup success rate").
		for _, alias := range allAliases {
			lowerAlias := strings.ToLower(alias)
			if strings.Contains(lowerQ, lowerAlias) {
				score += 2.0
				break
			}
		}

		if score > 0 {
			candidates = append(candidates, Candidate{
				ID:    id,
				Label: m.Label,
				Score: score,
				Type:  "metric",
			})
		}
	}

	sortByScoreDesc(candidates)
	if len(candidates) > limit {
		return candidates[:limit]
	}
	return candidates
}

// keywordSearchDimensions searches dimensions by token overlap.
func (r *Retriever) keywordSearchDimensions(question string, limit int) []Candidate {
	questionTokens := tokenize(question)
	var candidates []Candidate

	for id, d := range r.cat.Dimensions {
		if d.SelectableOnly {
			continue // not selectable as grouping dimension
		}

		score := 0.0
		if s := scoreTokenOverlap(questionTokens, tokenize(d.Label)); s > score {
			score = s * 2
		}
		for _, alias := range d.Aliases {
			if s := scoreTokenOverlap(questionTokens, tokenize(alias)); s > score {
				score = s * 1.5
			}
		}

		lowerQ := strings.ToLower(question)
		lowerID := strings.ToLower(id)
		if strings.Contains(lowerQ, lowerID) {
			score += 3.0
		}

		for _, alias := range d.Aliases {
			lowerAlias := strings.ToLower(alias)
			if strings.Contains(lowerQ, lowerAlias) {
				score += 2.0
				break
			}
		}

		if score > 0 {
			candidates = append(candidates, Candidate{
				ID:    id,
				Label: d.Label,
				Score: score,
				Type:  "dimension",
			})
		}
	}

	sortByScoreDesc(candidates)
	if len(candidates) > limit {
		return candidates[:limit]
	}
	return candidates
}

// keywordSearchFilters searches filters by token overlap.
func (r *Retriever) keywordSearchFilters(question string, limit int) []Candidate {
	questionTokens := tokenize(question)
	var candidates []Candidate

	for id, f := range r.cat.Filters {
		score := 0.0
		if s := scoreTokenOverlap(questionTokens, tokenize(f.Label)); s > score {
			score = s * 2
		}
		for _, alias := range f.Aliases {
			if s := scoreTokenOverlap(questionTokens, tokenize(alias)); s > score {
				score = s * 1.5
			}
		}

		lowerQ := strings.ToLower(question)
		lowerID := strings.ToLower(id)
		if strings.Contains(lowerQ, lowerID) {
			score += 3.0
		}

		for _, alias := range f.Aliases {
			lowerAlias := strings.ToLower(alias)
			if strings.Contains(lowerQ, lowerAlias) {
				score += 2.0
				break
			}
		}

		if score > 0 {
			candidates = append(candidates, Candidate{
				ID:    id,
				Label: f.Label,
				Score: score,
				Type:  "filter",
			})
		}
	}

	sortByScoreDesc(candidates)
	if len(candidates) > limit {
		return candidates[:limit]
	}
	return candidates
}

// embeddingSearch performs vector similarity search.
func (r *Retriever) embeddingSearch(ctx context.Context, question string, limit int) []Candidate {
	questionVec := r.embedText(ctx, question)
	if len(questionVec) == 0 {
		return nil
	}

	r.mu.RLock()
	defer r.mu.RUnlock()

	var candidates []Candidate
	for id, vec := range r.embeddings {
		sim := cosineSimilarity(questionVec, vec)
		if sim <= 0.1 {
			continue // threshold to avoid noise
		}
		// Tipe diambil dari index — sebelumnya SEMUA hasil embedding dilabeli
		// "metric", sehingga dimensi dan filter yang ketemu lewat vektor masuk
		// ke enum metric dan langsung ditolak validator.
		types := r.itemTypes[id]
		if len(types) == 0 {
			types = []string{"metric"}
		}
		// Satu kandidat PER TIPE: ID yang dipakai dimensi sekaligus filter harus
		// muncul sebagai dua-duanya, kalau tidak salah satunya kehilangan skor
		// embedding sepenuhnya.
		for _, itemType := range types {
			candidates = append(candidates, Candidate{
				ID:    id,
				Label: r.getLabel(itemType, id),
				Score: sim,
				Type:  itemType,
			})
		}
	}

	sortByScoreDesc(candidates)
	if len(candidates) > limit {
		return candidates[:limit]
	}
	return candidates
}

// embedText menghasilkan embedding untuk satu teks lewat client.
//
// Sebelumnya fungsi ini mengembalikan nil dengan komentar "in production this
// calls ...", sehingga embeddingSearch selalu kosong dan seluruh retrieval
// diam-diam berjalan keyword-only — bge-m3 tidak pernah terpakai sama sekali.
func (r *Retriever) embedText(ctx context.Context, text string) []float32 {
	if r.client == nil {
		return nil
	}
	vectors, err := r.client.Embed(ctx, []string{text})
	if err != nil {
		log.Printf("[retriever] embedding pertanyaan gagal, lanjut keyword-only: %v", err)
		return nil
	}
	if len(vectors) == 0 {
		return nil
	}
	return vectors[0]
}

// tokenize splits a string into lowercase tokens.
func tokenize(s string) []string {
	s = strings.ToLower(s)
	var tokens []string
	for _, word := range strings.Fields(s) {
		// Remove common punctuation.
		cleaned := strings.Trim(word, ".,;:!?\"'()[]{}")
		if cleaned != "" {
			tokens = append(tokens, cleaned)
		}
	}
	return tokens
}

// scoreTokenOverlap calculates the overlap score between two token sets.
func scoreTokenOverlap(queryTokens, catalogTokens []string) float64 {
	if len(queryTokens) == 0 || len(catalogTokens) == 0 {
		return 0
	}

	querySet := make(map[string]bool, len(queryTokens))
	for _, t := range queryTokens {
		querySet[t] = true
	}

	matchCount := 0
	for _, t := range catalogTokens {
		if querySet[t] {
			matchCount++
		}
	}

	return float64(matchCount) / float64(len(queryTokens))
}

// cosineSimilarity calculates the cosine similarity between two vectors.
func cosineSimilarity(a, b []float32) float64 {
	if len(a) != len(b) || len(a) == 0 {
		return 0
	}

	var dotProduct, normA, normB float64
	for i := range a {
		dotProduct += float64(a[i]) * float64(b[i])
		normA += float64(a[i]) * float64(a[i])
		normB += float64(b[i]) * float64(b[i])
	}

	if normA == 0 || normB == 0 {
		return 0
	}

	return dotProduct / (math.Sqrt(normA) * math.Sqrt(normB))
}

// sortByScoreDesc sorts candidates by score descending.
// sortByScoreDesc mengurutkan kandidat: skor tertinggi dulu, lalu ID menaik.
//
// TIEBREAK ID ITU WAJIB, bukan kerapian. Versi sebelumnya hanya membandingkan
// skor, jadi kandidat berskor SAMA mempertahankan urutan masukan — dan urutan
// masukan berasal dari penggabungan hasil keyword dan embedding yang bisa
// bergeser antar proses.
//
// Akibatnya terlihat di eval: dengan temperature 0 seluruh output model sudah
// identik antar run, tapi daftar `candidates` pada g006/g023/g026 tetap
// berbeda. Urutan itu menentukan urutan enum yang dikirim ke model, jadi
// membiarkannya menyisakan satu sumber ketidakpastian tepat di jalur yang baru
// saja dibuat deterministik.
func sortByScoreDesc(candidates []Candidate) {
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].Score != candidates[j].Score {
			return candidates[i].Score > candidates[j].Score
		}
		return candidates[i].ID < candidates[j].ID
	})
}

// saveCache writes embeddings to disk as JSON.
func (r *Retriever) saveCache() error {
	if !r.hasEmbedding || len(r.embeddings) == 0 {
		return nil // nothing to save
	}

	data, err := json.Marshal(map[string]any{
		"embeddings": r.embeddings,
		"text_index": r.textIndex,
	})
	if err != nil {
		return fmt.Errorf("marshal embeddings: %w", err)
	}

	dir := filepath.Dir(r.cachePath)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return fmt.Errorf("create cache dir: %w", err)
		}
	}

	if err := os.WriteFile(r.cachePath, data, 0644); err != nil {
		return fmt.Errorf("write cache file: %w", err)
	}

	log.Printf("[retriever] cached embeddings to %s (%d vectors)", r.cachePath, len(r.embeddings))
	return nil
}

// loadCache loads embeddings from disk.
func (r *Retriever) loadCache() error {
	data, err := os.ReadFile(r.cachePath)
	if err != nil {
		return fmt.Errorf("read cache file: %w", err)
	}

	var cached struct {
		Embeddings map[string][]float32 `json:"embeddings"`
		TextIndex  map[string]string    `json:"text_index"`
	}
	if err := json.Unmarshal(data, &cached); err != nil {
		return fmt.Errorf("unmarshal cache: %w", err)
	}
	if len(cached.Embeddings) == 0 {
		return fmt.Errorf("no embeddings in cache")
	}

	// Cache HARUS cocok dengan catalog yang baru dibaca. Kalau tidak, tolak —
	// biar EnsureEmbeddings membangunnya ulang.
	if err := r.cacheIsFresh(cached.TextIndex, cached.Embeddings); err != nil {
		return err
	}

	// textIndex tidak ditimpa dari cache: cacheIsFresh sudah memastikan isinya
	// identik, dan yang jadi acuan tetap catalog, bukan file cache.
	for id, vec := range cached.Embeddings {
		r.embeddings[id] = vec
	}

	r.hasEmbedding = true
	log.Printf("[retriever] loaded %d embeddings from cache", len(r.embeddings))
	return nil
}

// cacheIsFresh membandingkan isi cache dengan text index yang BARU dibangun
// dari catalog.
//
// KENAPA WAJIB: loadCache dulu menyetel hasEmbedding = true begitu file-nya
// terbaca, dan EnsureEmbeddings pulang lebih awal kalau flag itu true. Efeknya,
// item catalog yang baru ditambahkan TIDAK PERNAH dapat embedding, dan item
// yang alias-nya diubah tetap memakai vektor lama — tanpa satu pun error.
// Retrieval tetap "jalan", cuma separuh buta pada item yang justru baru diminta
// client. Terbukti nyata saat 5 dimensi + 6 filter network_cell ditambahkan
// pada 2026-07-30: cache lama berisi 20 item, catalog 29.
//
// Perbedaan di ARAH MANA PUN membatalkan cache — item hilang, item baru, atau
// teks yang berubah. Vektor sisa untuk item yang sudah dihapus dari catalog
// sama berbahayanya: embeddingSearch mengiterasi r.embeddings, jadi ID mati
// akan terus muncul sebagai kandidat.
func (r *Retriever) cacheIsFresh(cachedText map[string]string, cachedVecs map[string][]float32) error {
	for id, want := range r.textIndex {
		got, ok := cachedText[id]
		if !ok {
			return fmt.Errorf("cache basi: %q belum punya embedding", id)
		}
		if got != want {
			return fmt.Errorf("cache basi: teks %q berubah (label/alias diedit)", id)
		}
		if len(cachedVecs[id]) == 0 {
			return fmt.Errorf("cache basi: vektor %q kosong", id)
		}
	}
	for id := range cachedText {
		if _, ok := r.textIndex[id]; !ok {
			return fmt.Errorf("cache basi: %q sudah tidak ada di catalog", id)
		}
	}
	return nil
}

// EmbeddingClient is the interface for generating embeddings.
type EmbeddingClient interface {
	Embed(ctx context.Context, texts []string) ([][]float32, error)
}

// BuildEmbeddingsWithClient generates embeddings using the provided client and saves to cache.
func (r *Retriever) BuildEmbeddingsWithClient(ctx context.Context, client EmbeddingClient) error {
	r.BuildTextIndex()

	items := make([]string, 0, len(r.textIndex))
	for _, text := range r.textIndex {
		items = append(items, text)
	}

	log.Printf("[retriever] generating %d embeddings via LLM...", len(items))

	vectors, err := client.Embed(ctx, items)
	if err != nil {
		return fmt.Errorf("embedding generation failed: %w", err)
	}

	if len(vectors) != len(items) {
		return fmt.Errorf("expected %d vectors, got %d", len(items), len(vectors))
	}

	// Store embeddings.
	idx := 0
	for id := range r.textIndex {
		r.embeddings[id] = vectors[idx]
		idx++
	}

	r.hasEmbedding = true

	// Save to cache.
	if err := r.saveCache(); err != nil {
		log.Printf("[retriever] WARNING: failed to save cache: %v", err)
	}

	log.Printf("[retriever] generated and cached %d embeddings", len(r.embeddings))
	return nil
}
