package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// New creates a new Client using the provided Config.
func New(cfg Config) (Client, error) {
	if cfg.BaseURL == "" {
		// 127.0.0.1, bukan localhost: di Windows `localhost` sering resolve ke
		// ::1 (IPv6) lebih dulu, sementara LM Studio biasanya bind ke IPv4 saja.
		// Efeknya percobaan koneksi gagal dulu sebelum fallback — latency
		// tambahan yang tidak perlu, kadang connection refused.
		cfg.BaseURL = "http://127.0.0.1:1234/v1"
	}
	if cfg.StructuredMode == "" {
		cfg.StructuredMode = ModeResponseFormat
	}
	// TIDAK ada fallback untuk Temperature.
	//
	// Dulu `Temperature == 0` diam-diam diganti 0.1, jadi memilih 0 secara
	// sengaja MUSTAHIL — nilai nol tidak bisa dibedakan dari "belum diisi".
	// Untuk planner, 0 justru nilai yang benar: memetakan pertanyaan ke enum
	// yang sudah dibatasi bukan tugas kreatif, dan sampling acak cuma membuat
	// jawaban berubah-ubah antar request untuk pertanyaan yang sama.
	//
	// Nol juga default Go, jadi pemanggil yang tidak peduli tetap dapat
	// perilaku deterministik.
	if cfg.Timeout == 0 {
		cfg.Timeout = 30 * time.Second
	}
	if cfg.EmbedBaseURL == "" {
		cfg.EmbedBaseURL = cfg.BaseURL
	}

	// Normalisasi: BaseURL boleh ditulis dengan atau tanpa "/v1".
	// Dua-duanya lazim di dokumentasi provider, dan salah satunya dulu bikin
	// URL jadi ".../v1/v1/chat/completions" (404 di semua panggilan).
	cfg.BaseURL = normalizeBaseURL(cfg.BaseURL)
	cfg.EmbedBaseURL = normalizeBaseURL(cfg.EmbedBaseURL)

	return &openaiCompatible{
		cfg: cfg,
		httpClient: &http.Client{Timeout: cfg.Timeout},
	}, nil
}

// normalizeBaseURL memastikan URL berakhir tepat satu "/v1", tanpa trailing slash.
//
//	http://localhost:1234      -> http://localhost:1234/v1
//	http://localhost:1234/     -> http://localhost:1234/v1
//	http://localhost:1234/v1   -> http://localhost:1234/v1
//	http://localhost:1234/v1/  -> http://localhost:1234/v1
func normalizeBaseURL(raw string) string {
	u := strings.TrimRight(strings.TrimSpace(raw), "/")
	if u == "" {
		return ""
	}
	if !strings.HasSuffix(u, "/v1") {
		u += "/v1"
	}
	return u
}

type openaiCompatible struct {
	cfg        Config
	httpClient *http.Client
}

// chatPayload is the request body sent to OpenAI-compatible endpoints.
type chatPayload struct {
	Model            string                 `json:"model,omitempty"`
	Messages         []chatMessage          `json:"messages"`
	// TANPA omitempty — SENGAJA.
	//
	// `temperature: 0` adalah nilai yang kita mau, tapi omitempty membuang
	// justru nilai itu dari payload. Server lalu memakai default-nya sendiri
	// (0.7-0.8 di kebanyakan backend), yaitu kebalikan dari yang diminta —
	// dan tidak ada apa pun di log kita yang menunjukkan hal itu terjadi.
	Temperature float64 `json:"temperature"`
	MaxTokens        int                    `json:"max_tokens,omitempty"`
	ResponseFormat        *responseFormatPayload `json:"response_format,omitempty"`
	GuidedJSON            *map[string]any        `json:"guided_json,omitempty"`
	GuidedDecodingBackend string                 `json:"guided_decoding_backend,omitempty"`
	Format                *map[string]any        `json:"format,omitempty"`
	Stream                bool                   `json:"stream,omitempty"`
	// ReasoningEffort omitempty: server inference menolak kunci tak dikenal,
	// jadi field ini TIDAK boleh ikut terkirim kalau tidak diset.
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	// StreamOptions WAJIB diisi di mode streaming kalau jumlah token masih mau
	// dilaporkan. Tanpa `include_usage`, blok `usage` TIDAK pernah dikirim di
	// mode stream dan seluruh angka token di Trace jadi nol — termasuk
	// reasoning_tokens yang ditampilkan di UI.
	StreamOptions *streamOptions `json:"stream_options,omitempty"`
}

type streamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
	// ReasoningContent hanya terisi pada RESPONS dari model reasoning
	// (Qwen3.x, GLM). `omitempty` menjaga field ini tidak ikut terkirim pada
	// request — server inference menolak kunci yang tidak dikenal.
	ReasoningContent string `json:"reasoning_content,omitempty"`
}

type responseFormatPayload struct {
	Type       string               `json:"type"`
	JsonSchema *jsonSchemaWrapper   `json:"json_schema,omitempty"`
}

type jsonSchemaWrapper struct {
	Name     string    `json:"name"`
	Strict   bool      `json:"strict"`
	Schema   map[string]any  `json:"schema"`
}

// chatResponse is the response from OpenAI-compatible endpoints.
type chatResponse struct {
	Choices []chatChoice `json:"choices"`
	Usage   chatUsage    `json:"usage"`
	Error   *struct{ Message string } `json:"error,omitempty"`
}

type chatChoice struct {
	Message chatMessage `json:"message"`
	Index   int         `json:"index"`
	// FinishReason WAJIB dibaca. "length" berarti jawaban terpotong, dan pada
	// model reasoning itu biasanya berarti seluruh jatah max_tokens habis di
	// reasoning_content sehingga `content` balik KOSONG. Tanpa memeriksa ini,
	// truncation muncul di lapisan atas sebagai "output LLM bukan JSON valid"
	// — pesan yang menunjuk ke arah yang salah sama sekali.
	FinishReason string `json:"finish_reason"`
}

type chatUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
	Details          struct {
		ReasoningTokens int `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
}

// EmbedPayload is the request body for embedding endpoints.
type embedPayload struct {
	Model string   `json:"model"`
	Input []string `json:"input"`
}

// streamChunk adalah satu frame `data:` di respons mode streaming.
//
// PERHATIKAN `Choices` BISA KOSONG. Chunk terakhir yang membawa `usage` datang
// dengan `"choices":[]` — terverifikasi pada LM Studio + qwen3.6-35b-a3b. Kode
// non-streaming memperlakukan choices kosong sebagai error ("no choices in
// response"); menyalin cek itu apa adanya ke jalur streaming akan menggagalkan
// SETIAP request yang sebenarnya sukses, tepat di chunk terakhir.
type streamChunk struct {
	Choices []struct {
		Delta struct {
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *chatUsage                `json:"usage,omitempty"`
	Error *struct{ Message string } `json:"error,omitempty"`
}

// EmbedResponse is the response from embedding endpoints.
type embedResponse struct {
	Data []embedData `json:"data"`
	Error *struct{ Message string } `json:"error,omitempty"`
}

type embedData struct {
	Embedding []float32 `json:"embedding"`
}

func (c *openaiCompatible) Complete(ctx context.Context, req Request) (Response, error) {
	start := time.Now()

	payload, err := c.buildPayload(req)
	if err != nil {
		return Response{}, err
	}

	body, err := c.postChat(ctx, payload)
	if err != nil {
		return Response{}, err
	}

	var chatResp chatResponse
	if err := json.Unmarshal(body, &chatResp); err != nil {
		return Response{}, fmt.Errorf("unmarshal response: %w (body: %s)", err, string(body))
	}

	if chatResp.Error != nil {
		return Response{}, fmt.Errorf("API error: %s", chatResp.Error.Message)
	}

	if len(chatResp.Choices) == 0 {
		return Response{}, fmt.Errorf("no choices in response")
	}

	choice := chatResp.Choices[0]
	if err := c.validateCompletion(choice.Message.Content, choice.FinishReason, chatResp.Usage); err != nil {
		return Response{}, err
	}

	return Response{
		Content:         choice.Message.Content,
		Reasoning:       choice.Message.ReasoningContent,
		PromptTokens:    chatResp.Usage.PromptTokens,
		OutputTokens:    chatResp.Usage.CompletionTokens,
		ReasoningTokens: chatResp.Usage.Details.ReasoningTokens,
		Duration:        time.Since(start),
	}, nil
}

// buildPayload menyusun body chat/completions dari Request.
//
// Dipakai BERSAMA oleh Complete dan CompleteStream. Sengaja satu fungsi: dulu
// perbedaan sekecil apa pun antara dua jalur ini cuma muncul di produksi.
func (c *openaiCompatible) buildPayload(req Request) (chatPayload, error) {
	payload := chatPayload{
		Model:           c.cfg.Model,
		Temperature:     c.cfg.Temperature,
		MaxTokens:       c.cfg.MaxTokens,
		ReasoningEffort: c.cfg.ReasoningEffort,
	}

	// System prompt harus jadi pesan pertama dengan role "system".
	// Sebelumnya req.System diabaikan diam-diam, jadi model cuma menerima
	// pertanyaan mentah tanpa aturan, few-shot, maupun tanggal TODAY.
	systemContent := req.System
	if c.cfg.StructuredMode == ModePromptOnly && req.JSONSchema != nil {
		// Tanpa constrained decoding, schema harus ikut di prompt — kalau tidak,
		// model tidak punya petunjuk bentuk output sama sekali.
		schemaJSON, err := json.MarshalIndent(req.JSONSchema, "", "  ")
		if err != nil {
			return chatPayload{}, fmt.Errorf("marshal schema for prompt_only: %w", err)
		}
		systemContent += "\n\nBalas HANYA dengan JSON yang valid sesuai JSON Schema berikut:\n" +
			string(schemaJSON)
	}
	if c.cfg.DisableThinking && systemContent != "" {
		systemContent += "\n/no_think"
	}
	if systemContent != "" {
		payload.Messages = append(payload.Messages, chatMessage{
			Role:    "system",
			Content: systemContent,
		})
	}

	// Build messages.
	for _, msg := range req.Messages {
		payload.Messages = append(payload.Messages, chatMessage{
			Role:    msg.Role,
			Content: msg.Content,
		})
	}

	// Handle structured output based on mode.
	switch c.cfg.StructuredMode {
	case ModeResponseFormat:
		if req.JSONSchema != nil {
			payload.ResponseFormat = &responseFormatPayload{
				Type: "json_schema",
				JsonSchema: &jsonSchemaWrapper{
					Name:     req.SchemaName,
					Strict:   true,
					Schema:   req.JSONSchema,
				},
			}
		}
	case ModeGuidedJSON:
		if req.JSONSchema != nil {
			payload.GuidedJSON = &req.JSONSchema
			payload.GuidedDecodingBackend = "xgrammar"
		}
	case ModeOllamaFormat:
		if req.JSONSchema != nil {
			fm := make(map[string]any, len(req.JSONSchema))
			for k, v := range req.JSONSchema {
				fm[k] = v
			}
			payload.Format = &fm
			payload.Stream = false
		}
	case ModePromptOnly:
		// Schema sudah disuntikkan ke system prompt di atas.
	default:
		return chatPayload{}, fmt.Errorf("unknown structured mode: %s", c.cfg.StructuredMode)
	}

	return payload, nil
}

// newChatRequest menyusun HTTP request ke /chat/completions.
func (c *openaiCompatible) newChatRequest(ctx context.Context, payload chatPayload) (*http.Request, string, error) {
	jsonBody, err := json.Marshal(payload)
	if err != nil {
		return nil, "", fmt.Errorf("marshal chat payload: %w", err)
	}

	url := c.cfg.BaseURL + "/chat/completions"
	httpReq, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(jsonBody))
	if err != nil {
		return nil, url, fmt.Errorf("create request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if c.cfg.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)
	}
	return httpReq, url, nil
}

func (c *openaiCompatible) client() *http.Client {
	if c.httpClient != nil {
		return c.httpClient
	}
	return &http.Client{Timeout: c.cfg.Timeout}
}

// postChat mengirim payload dan mengembalikan body mentah (mode non-streaming).
func (c *openaiCompatible) postChat(ctx context.Context, payload chatPayload) ([]byte, error) {
	httpReq, url, err := c.newChatRequest(ctx, payload)
	if err != nil {
		return nil, err
	}

	resp, err := c.client().Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("HTTP request to %s: %w", url, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response body: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(body))
	}
	return body, nil
}

// validateCompletion menolak jawaban yang tidak layak dipakai.
//
// Dipakai BERSAMA oleh Complete dan CompleteStream — deteksi truncation ini
// mahal didapat (lihat catatan di chatChoice.FinishReason) dan tidak boleh
// hidup cuma di satu jalur.
func (c *openaiCompatible) validateCompletion(content, finishReason string, usage chatUsage) error {
	reasoning := usage.Details.ReasoningTokens

	// Content kosong TIDAK PERNAH jawaban yang sah. Kembalikan error yang
	// menyebut sebab sebenarnya beserta angkanya, supaya tidak perlu menebak.
	if strings.TrimSpace(content) == "" {
		if finishReason == "length" || (c.cfg.MaxTokens > 0 && reasoning >= c.cfg.MaxTokens) {
			return fmt.Errorf(
				"jawaban terpotong: max_tokens=%d habis sebelum content keluar "+
					"(finish_reason=%q, completion=%d token, di antaranya %d token reasoning). "+
					"Naikkan LLM_MAX_TOKENS, atau pakai model non-reasoning",
				c.cfg.MaxTokens, finishReason, usage.CompletionTokens, reasoning)
		}
		return fmt.Errorf(
			"model mengembalikan content kosong (finish_reason=%q, completion=%d token, %d token reasoning)",
			finishReason, usage.CompletionTokens, reasoning)
	}

	// Terpotong tapi masih ada isi: JSON-nya hampir pasti tidak lengkap.
	// Lebih baik gagal di sini daripada di parser dengan pesan menyesatkan.
	if finishReason == "length" {
		return fmt.Errorf(
			"jawaban terpotong di max_tokens=%d (%d token reasoning); JSON tidak lengkap. "+
				"Naikkan LLM_MAX_TOKENS, atau pakai model non-reasoning",
			c.cfg.MaxTokens, reasoning)
	}

	return nil
}

// CompleteStream menjalankan chat completion dalam mode streaming.
//
// Bentuk chunk yang di-handle di sini TERVERIFIKASI lewat spike langsung ke
// LM Studio + qwen3.6-35b-a3b, bukan dari dokumentasi:
//
//	data: {"choices":[{"delta":{"reasoning_content":"Here"},"finish_reason":null}]}
//	data: {"choices":[{"delta":{"content":"{"},"finish_reason":null}]}
//	data: {"choices":[{"delta":{},"finish_reason":"stop"}]}      <- delta KOSONG
//	data: {"choices":[],"usage":{...}}                           <- choices KOSONG
//	data: [DONE]
//
// Tiga hal yang harus dipegang dan gampang salah:
//
//  1. `finish_reason` datang di chunk TERSENDIRI dengan delta kosong, bukan
//     menempel di chunk token terakhir.
//  2. Chunk `usage` punya `choices: []`. Ini BUKAN error.
//  3. Reasoning keluar di field khusus `delta.reasoning_content` — pada model
//     ini TIDAK pernah sebagai tag <think> di dalam content.
//
// `stream: true` terbukti hidup berdampingan dengan `response_format:
// json_schema`: constrained decoding tetap ditegakkan, enum tetap dipatuhi.
func (c *openaiCompatible) CompleteStream(ctx context.Context, req Request, onDelta func(Delta)) (Response, error) {
	start := time.Now()

	payload, err := c.buildPayload(req)
	if err != nil {
		return Response{}, err
	}
	// Di-set SETELAH buildPayload: ModeOllamaFormat memaksa Stream=false, dan
	// di jalur ini kita memang minta sebaliknya.
	payload.Stream = true
	payload.StreamOptions = &streamOptions{IncludeUsage: true}

	httpReq, url, err := c.newChatRequest(ctx, payload)
	if err != nil {
		return Response{}, err
	}
	httpReq.Header.Set("Accept", "text/event-stream")

	// CATATAN: http.Client.Timeout mencakup SELURUH siklus termasuk pembacaan
	// body, jadi di mode streaming ia membatasi total durasi generasi — bukan
	// cuma waktu sampai header. LLM_TIMEOUT (300s) sudah jauh di atas generasi
	// terukur (~61s), tapi kalau nanti mepet, longgarkan di sana.
	resp, err := c.client().Do(httpReq)
	if err != nil {
		return Response{}, fmt.Errorf("HTTP request to %s: %w", url, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
		return Response{}, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(body))
	}

	var (
		content      strings.Builder
		reasoning    strings.Builder
		usage        chatUsage
		finishReason string
	)

	sc := bufio.NewScanner(resp.Body)
	// Default Scanner menyerah di baris >64 KB. Chunk streaming jauh lebih
	// kecil dari itu, tapi batas longgar lebih murah daripada gagal misterius
	// di tengah jawaban.
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)

	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		// Baris kosong = pemisah frame. Baris ":" = komentar keep-alive.
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		data, ok := strings.CutPrefix(line, "data:")
		if !ok {
			continue
		}
		data = strings.TrimSpace(data)
		if data == "[DONE]" {
			break
		}

		var chunk streamChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return Response{}, fmt.Errorf("chunk stream bukan JSON valid: %w (raw: %.200s)", err, data)
		}
		if chunk.Error != nil {
			return Response{}, fmt.Errorf("API error: %s", chunk.Error.Message)
		}
		if chunk.Usage != nil {
			usage = *chunk.Usage
		}
		if len(chunk.Choices) == 0 {
			continue // chunk usage — lihat catatan di streamChunk.
		}

		ch := chunk.Choices[0]
		if ch.FinishReason != "" {
			finishReason = ch.FinishReason
		}
		if d := ch.Delta.ReasoningContent; d != "" {
			reasoning.WriteString(d)
			if onDelta != nil {
				onDelta(Delta{Reasoning: d})
			}
		}
		if d := ch.Delta.Content; d != "" {
			content.WriteString(d)
			if onDelta != nil {
				onDelta(Delta{Content: d})
			}
		}
	}
	if err := sc.Err(); err != nil {
		// Termasuk ctx dibatalkan — user menekan Stop, atau koneksi putus.
		return Response{}, fmt.Errorf("membaca stream dari %s: %w", url, err)
	}

	if err := c.validateCompletion(content.String(), finishReason, usage); err != nil {
		return Response{}, err
	}

	return Response{
		Content:         content.String(),
		Reasoning:       reasoning.String(),
		PromptTokens:    usage.PromptTokens,
		OutputTokens:    usage.CompletionTokens,
		ReasoningTokens: usage.Details.ReasoningTokens,
		Duration:        time.Since(start),
	}, nil
}

func (c *openaiCompatible) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if ctx == nil {
		// http.NewRequestWithContext menolak nil context dengan error yang
		// membingungkan. Lebih baik jelas di sini.
		return nil, fmt.Errorf("Embed: context tidak boleh nil")
	}
	if len(texts) == 0 {
		return nil, nil
	}

	payload := embedPayload{
		Model: c.cfg.EmbedModel,
		Input: texts,
	}

	jsonBody, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal embed payload: %w", err)
	}

	url := c.cfg.EmbedBaseURL + "/embeddings"
	httpReq, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(jsonBody))
	if err != nil {
		return nil, fmt.Errorf("create embed request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if c.cfg.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)
	}

	client := c.httpClient
	if client == nil {
		client = &http.Client{Timeout: c.cfg.Timeout}
	}

	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("HTTP request to %s: %w", url, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read embed response body: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(body))
	}

	var embedResp embedResponse
	if err := json.Unmarshal(body, &embedResp); err != nil {
		return nil, fmt.Errorf("unmarshal embed response: %w (body: %s)", err, string(body))
	}

	if embedResp.Error != nil {
		return nil, fmt.Errorf("API error: %s", embedResp.Error.Message)
	}

	vectors := make([][]float32, len(embedResp.Data))
	for i, d := range embedResp.Data {
		vectors[i] = d.Embedding
	}

	return vectors, nil
}

// Probe menjalankan checklist spike M0 (docs/LLM_PROVIDERS.md).
//
// Bentuk yang diuji sengaja meniru QueryIntent yang sebenarnya: enum panjang
// (meniru kandidat metric hasil retrieval), array of object bersarang (meniru
// `filters`), `required`, dan `additionalProperties: false`.
//
// `pattern` SENGAJA tidak diuji — constrained decoding LM Studio lewat grammar
// GBNF sering tidak menegakkannya, dan sistem memang tidak bergantung padanya
// (tanggal di-resolve di Go).
func (c *openaiCompatible) Probe(ctx context.Context) error {
	// Enum panjang: 25 item, seukuran kandidat metric yang dikirim per request.
	longEnum := make([]string, 25)
	allowed := make(map[string]bool, 25)
	for i := range longEnum {
		id := fmt.Sprintf("metric_%02d", i)
		longEnum[i] = id
		allowed[id] = true
	}

	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"metrics": map[string]any{
				"type":     "array",
				"minItems": 1,
				"items":    map[string]any{"type": "string", "enum": longEnum},
			},
			"time_grain": map[string]any{
				"type": "string", "enum": []string{"day", "week", "month"},
			},
			"filters": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"field":    map[string]any{"type": "string", "enum": []string{"region", "site_id"}},
						"operator": map[string]any{"type": "string", "enum": []string{"eq", "in"}},
						"values":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					},
					"required":             []string{"field", "operator", "values"},
					"additionalProperties": false,
				},
			},
		},
		"required":             []string{"metrics", "time_grain"},
		"additionalProperties": false,
	}

	// Pertanyaan divariasikan supaya 20 iterasi tidak sekadar mengulang jawaban
	// yang sama — kalau konstan, probe-nya nyaris tidak membuktikan apa pun.
	questions := []string{
		"Pilih dua metric dan grain mingguan, filter region PUMA.",
		"Pilih satu metric, grain harian, tanpa filter.",
		"Pilih tiga metric dan grain bulanan, filter site_id AMB002.",
		"Pilih metric apa saja, grain harian, filter region JAKARTA.",
	}

	const iterations = 20
	for i := 0; i < iterations; i++ {
		req := Request{
			System:     "Balas hanya dengan JSON sesuai schema. Gunakan hanya nilai yang diizinkan.",
			Messages:   []Message{{Role: "user", Content: questions[i%len(questions)]}},
			JSONSchema: schema,
			SchemaName: "probe_query_intent",
		}

		resp, err := c.Complete(ctx, req)
		if err != nil {
			return fmt.Errorf("probe iterasi %d gagal: %w", i+1, err)
		}

		var result struct {
			Metrics   []string `json:"metrics"`
			TimeGrain string   `json:"time_grain"`
			Filters   []struct {
				Field    string   `json:"field"`
				Operator string   `json:"operator"`
				Values   []string `json:"values"`
			} `json:"filters"`
		}
		if err := json.Unmarshal([]byte(resp.Content), &result); err != nil {
			return fmt.Errorf("probe iterasi %d: output bukan JSON valid: %w (raw: %s)",
				i+1, err, resp.Content)
		}

		if len(result.Metrics) == 0 {
			return fmt.Errorf("probe iterasi %d: minItems TIDAK ditegakkan — metrics kosong", i+1)
		}
		for _, m := range result.Metrics {
			if !allowed[m] {
				return fmt.Errorf(
					"probe iterasi %d: enum TIDAK ditegakkan — dapat metric %q yang tidak ada di enum 25 item",
					i+1, m)
			}
		}
		switch result.TimeGrain {
		case "day", "week", "month":
		default:
			return fmt.Errorf("probe iterasi %d: enum TIDAK ditegakkan — time_grain %q", i+1, result.TimeGrain)
		}
		for _, f := range result.Filters {
			if f.Field != "region" && f.Field != "site_id" {
				return fmt.Errorf(
					"probe iterasi %d: enum bersarang TIDAK ditegakkan — filters.field %q", i+1, f.Field)
			}
			if f.Operator != "eq" && f.Operator != "in" {
				return fmt.Errorf(
					"probe iterasi %d: enum bersarang TIDAK ditegakkan — filters.operator %q", i+1, f.Operator)
			}
		}
	}

	return nil
}
