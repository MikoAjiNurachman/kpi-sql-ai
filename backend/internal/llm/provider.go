// Package llm membungkus endpoint inference di balik satu interface.
//
// KENAPA ADA ABSTRAKSI INI:
// PoC dikembangkan di LM Studio (desktop, laptop dev). Produksi kemungkinan
// besar pindah ke vLLM di server client. Dua-duanya OpenAI-compatible, jadi
// perpindahan idealnya cuma ganti env var — bukan ganti kode.
//
// Yang benar-benar beda antar provider CUMA satu hal: cara meminta structured
// output. Sisanya (chat completions, embeddings) sudah sama-sama mengikuti
// bentuk OpenAI. Karena itu paket ini punya SATU implementasi client, dengan
// satu switch di bagian structured output.
package llm

import (
	"context"
	"time"
)

// StructuredMode menentukan cara JSON Schema dikirim ke server inference.
// Ini satu-satunya sumber perbedaan antar provider.
type StructuredMode string

const (
	// ModeResponseFormat — gaya OpenAI:
	//   "response_format": {"type":"json_schema","json_schema":{"name":...,"strict":true,"schema":{...}}}
	// Didukung LM Studio dan vLLM versi baru. INI DEFAULT — satu jalur kode
	// untuk dev (LM Studio) dan produksi (vLLM).
	ModeResponseFormat StructuredMode = "response_format"

	// ModeGuidedJSON — khas vLLM, lewat extra_body:
	//   "guided_json": {...}, "guided_decoding_backend": "xgrammar"
	// Fallback kalau vLLM di server client versinya lama.
	ModeGuidedJSON StructuredMode = "guided_json"

	// ModeOllamaFormat — khas Ollama, field top-level:
	//   "format": {...}
	ModeOllamaFormat StructuredMode = "ollama_format"

	// ModePromptOnly — tanpa constrained decoding. Schema cuma ditempel di
	// prompt, output diparsing longgar lalu divalidasi keras di Go.
	//
	// PILIHAN TERAKHIR. Akurasi turun dan butuh retry. Kalau mode ini yang
	// dipakai di produksi, catat sebagai risiko terbuka ke client — jangan
	// diam-diam dianggap setara.
	ModePromptOnly StructuredMode = "prompt_only"
)

// Config seluruhnya berasal dari env var. Tidak ada nilai provider yang
// di-hardcode di kode — pindah LM Studio -> vLLM harus cukup lewat config.
type Config struct {
	BaseURL        string        // LM_STUDIO: http://127.0.0.1:1234/v1
	APIKey         string        // LM Studio abaikan; vLLM opsional
	Model          string        // nama model sesuai yang di-load di server
	StructuredMode StructuredMode

	// Temperature 0 untuk planner — ini bukan tugas kreatif, dan nilai acak
	// membuat pertanyaan yang sama dijawab berbeda antar request.
	//
	// TIDAK punya nilai default: 0 adalah pilihan yang sah, jadi memberinya
	// fallback berarti nilai itu tidak pernah bisa dipakai.
	Temperature float64
	MaxTokens   int
	Timeout     time.Duration

	// DisableThinking menambahkan penanda /no_think ke system prompt.
	//
	// PERINGATAN — TERUKUR TIDAK BEKERJA PADA qwen3.6-35b-a3b.
	// Diuji lewat server sungguhan 2026-08-02: dengan flag ini menyala, model
	// tetap memproduksi 1380 potongan reasoning (4564 karakter) dan total
	// latency tidak bergerak dari baseline. /no_think adalah konvensi Qwen3
	// generasi lama; Qwen3.6 mengabaikannya.
	//
	// Untuk model itu pakai ReasoningEffort di bawah. Flag ini dipertahankan
	// karena masih relevan untuk model lain (Qwen3.0-3.2, GLM).
	DisableThinking bool

	// ReasoningEffort diteruskan apa adanya sebagai `reasoning_effort`.
	//
	// Kosong = jangan kirim field ini sama sekali (perilaku default server).
	//
	// Ini SATU-SATUNYA cara yang terbukti mematikan reasoning pada
	// qwen3.6-35b-a3b di LM Studio. Perbandingan langsung, prompt identik:
	//
	//	(tidak dikirim)          28.6 s   756 token reasoning
	//	reasoning_effort=low     31.2 s   873 token reasoning   <- tidak berpengaruh
	//	chat_template_kwargs     31.4 s   883 token reasoning   <- tidak berpengaruh
	//	reasoning_effort=none     2.0 s     0 token reasoning   <- bekerja
	//
	// Pada 5 pertanyaan berurutan: 21.2 detik total lawan 451.6 detik.
	//
	// DAMPAK AKURASINYA BELUM DIUKUR pada prompt sistem yang sebenarnya.
	// Sebelum menyalakan ini di produksi, jalankan cmd/evalrun dengan dan tanpa
	// nilai ini lalu bandingkan — itulah gunanya gold set. Jangan menyimpulkan
	// dari kecepatannya saja.
	ReasoningEffort string

	// EmbedBaseURL boleh sama dengan BaseURL. Di LM Studio, model embedding
	// dilayani dari server yang sama, jadi Ollama tidak diperlukan saat dev.
	EmbedBaseURL string
	EmbedModel   string
}

type Request struct {
	System string
	Messages []Message
	// JSONSchema dibangun ULANG setiap request oleh planner.BuildSchema,
	// dengan enum diisi kandidat hasil retrieval. Lihat PLAN.md §1 (P2).
	// Nil = free-form (jangan dipakai di jalur planner).
	JSONSchema map[string]any
	SchemaName string
}

type Message struct {
	Role    string // system | user | assistant
	Content string
}

type Response struct {
	Content string
	// Reasoning adalah jejak penalaran model, terpisah dari jawaban.
	// Kosong untuk model non-reasoning. Tidak pernah diparsing sebagai JSON —
	// isinya prosa bebas, dipakai murni untuk ditampilkan ke user.
	Reasoning       string
	PromptTokens    int
	OutputTokens    int
	ReasoningTokens int
	Duration        time.Duration
}

// Delta adalah satu potongan hasil generasi dari CompleteStream.
//
// Tepat SATU dari kedua field terisi per delta — server inference tidak pernah
// mengirim reasoning dan content dalam chunk yang sama.
type Delta struct {
	// Reasoning berisi potongan jejak penalaran (delta.reasoning_content).
	Reasoning string
	// Content berisi potongan jawaban (delta.content) — pada jalur planner ini
	// adalah pecahan JSON QueryIntent, jadi TIDAK layak ditampilkan mentah ke
	// user. Disediakan supaya pemanggil bisa mengukur progres.
	Content string
}

// Client sengaja kecil. Satu implementasi (openaiCompatible) melayani semua
// provider; yang bercabang cuma encoding structured output.
type Client interface {
	Complete(ctx context.Context, req Request) (Response, error)
	// CompleteStream sama dengan Complete, tapi memanggil onDelta setiap kali
	// server mengirim potongan baru. Response yang dikembalikan identik dengan
	// hasil Complete — pemanggil yang tidak peduli progres boleh pakai
	// Complete saja.
	//
	// onDelta boleh nil. Dipanggil SINKRON dari goroutine pemanggil, jadi
	// jangan melakukan kerja berat di dalamnya: setiap penundaan menahan
	// pembacaan chunk berikutnya.
	//
	// KENAPA STREAMING PENTING DI SINI: pada qwen3.6-35b-a3b terukur 2626 dari
	// 2740 token output adalah reasoning (96%). Tanpa streaming, 96% waktu
	// tunggu itu tidak terlihat sama sekali oleh user.
	CompleteStream(ctx context.Context, req Request, onDelta func(Delta)) (Response, error)
	Embed(ctx context.Context, texts []string) ([][]float32, error)
	// Probe dipakai M0 spike dan health check: kirim schema enum sempit,
	// pastikan server benar-benar mematuhi. Lihat docs/LLM_PROVIDERS.md.
	Probe(ctx context.Context) error
}

// Implementasi: client.go — SATU struct openaiCompatible untuk semua provider,
// dengan satu switch cfg.StructuredMode di buildPayload.
//
// JANGAN bikin satu struct per provider. Perbedaannya cuma sebaris; menduplikasi
// seluruh client per provider bikin drift dan bug yang cuma muncul di produksi.
//
// ATURAN KERAS SOAL LM STUDIO — terbukti lewat pengujian, bukan dugaan:
//
//  1. WAJIB endpoint OpenAI-compatible (/v1/chat/completions).
//     API native LM Studio (/api/v1/chat) MENOLAK `response_format` dan tidak
//     punya padanan apa pun, jadi tidak ada constrained decoding di sana —
//     memakainya berarti membuang P2.
//
//  2. JANGAN pakai `pattern` di JSON Schema. Constrained decoding LM Studio
//     lewat konversi grammar GBNF (llama.cpp), dan `pattern` membuat konversi
//     itu gagal total:
//     HTTP 400 "Failed to initialize samplers: failed to parse grammar"
//     untuk SETIAP request. Validasi format tetap dilakukan di Go.
//
// Yang sudah terbukti ditegakkan: enum (termasuk enum panjang dan bersarang),
// required, additionalProperties, minItems.
