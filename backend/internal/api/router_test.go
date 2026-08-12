package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"kpi-sql-ai/backend/internal/catalog"
	"kpi-sql-ai/backend/internal/llm"
)

// fakeLLM mengembalikan satu jawaban tetap. Tidak ada jaringan, tidak ada
// GPU — test ini soal KONTRAK HTTP, bukan soal kualitas model.
type fakeLLM struct {
	content string
	calls   int
}

func (f *fakeLLM) Complete(ctx context.Context, req llm.Request) (llm.Response, error) {
	f.calls++
	return llm.Response{Content: f.content}, nil
}

// CompleteStream meniru server yang benar-benar mengalirkan jawaban: reasoning
// dulu sepotong-sepotong, baru content. Sengaja TIDAK sekadar memanggil
// Complete lalu mengirim satu delta besar — yang diuji justru penanganan
// potongan.
func (f *fakeLLM) CompleteStream(ctx context.Context, req llm.Request, onDelta func(llm.Delta)) (llm.Response, error) {
	f.calls++
	const reasoning = "mikir dulu sebentar"
	if onDelta != nil {
		for _, w := range strings.Fields(reasoning) {
			onDelta(llm.Delta{Reasoning: w + " "})
		}
		for _, chunk := range chunkString(f.content, 8) {
			onDelta(llm.Delta{Content: chunk})
		}
	}
	return llm.Response{Content: f.content, Reasoning: reasoning}, nil
}

func chunkString(s string, n int) []string {
	var out []string
	for len(s) > n {
		out = append(out, s[:n])
		s = s[n:]
	}
	if s != "" {
		out = append(out, s)
	}
	return out
}

// Embed sengaja gagal: retriever jatuh ke keyword-only, dan itu justru yang
// diinginkan di test — hasil retrieval jadi deterministik tanpa model embedding.
func (f *fakeLLM) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	return nil, context.Canceled
}

func (f *fakeLLM) Probe(ctx context.Context) error { return nil }

func loadCatalog(t *testing.T) *catalog.Catalog {
	t.Helper()
	cat, err := catalog.Load("../../catalog")
	if err != nil {
		t.Fatalf("load catalog: %v", err)
	}
	return cat
}

// priorIntent dipakai supaya gate ambiguitas P5 (yang hanya berlaku untuk
// pertanyaan berdiri sendiri) tidak ikut campur. Yang diuji di sini bukan
// gate-nya, tapi apa yang dikembalikan /ask.
const priorIntentJSON = `{
	"metrics": ["cell_availability"],
	"dimensions": ["site"],
	"time_grain": "day",
	"date_from": "2023-12-01",
	"date_to": "2023-12-31",
	"filters": [{"field": "region", "operator": "eq", "values": ["PUMA"]}]
}`

func postJSON(t *testing.T, h http.Handler, path, body string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	var payload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("respons %s bukan JSON: %v\nbody: %s", path, err, rec.Body.String())
	}
	return rec.Code, payload
}

// TestAskNeverExecutes menjaga feedback client 2026-07-29: "ngga perlu execute
// query ketika prompt awal, cukup generate sql nya saja".
//
// Router dibangun TANPA DSN sama sekali. Kalau suatu saat ada yang menyelipkan
// eksekusi ke dalam /ask, test ini merah — bukan karena assert-nya, tapi karena
// jalur itu tidak punya database untuk dituju.
func TestAskNeverExecutes(t *testing.T) {
	cat := loadCatalog(t)
	fake := &fakeLLM{content: priorIntentJSON}

	// dbDSN = "" DAN appDSN = "": tidak ada database di seluruh test ini.
	h := NewRouterFull(cat, fake, "", "", "")

	code, payload := postJSON(t, h, "/api/v1/ask", `{
		"question": "sama tapi weekly",
		"prior_intent": `+priorIntentJSON+`
	}`)

	if code != http.StatusOK {
		t.Fatalf("status = %d, mau 200. body: %+v", code, payload)
	}

	sql, _ := payload["sql"].(string)
	if sql == "" {
		t.Fatalf("/ask tidak mengembalikan sql. payload: %+v", payload)
	}
	if !strings.Contains(strings.ToLower(sql), "select") {
		t.Errorf("sql tidak terlihat seperti SELECT:\n%s", sql)
	}

	// Bukti tidak ada eksekusi: /ask tidak boleh punya bentuk hasil query.
	for _, k := range []string{"rows", "columns", "row_count", "meta"} {
		if _, ada := payload[k]; ada {
			t.Errorf("/ask mengembalikan %q — itu bentuk HASIL EKSEKUSI, bukan generate", k)
		}
	}
}

// TestAskReturnsUnmaskedSQL menjaga feedback client 2026-07-29: "parameter di
// query hasil generate ngga perlu di masking exp. $1 dll".
//
// Dua-duanya wajib ada dalam SATU respons:
//   - sql         : tetap berparameter — ini yang dieksekusi (guardrail #8)
//   - sql_display : nilai sudah literal — ini yang dibaca & disalin user
//
// Menghilangkan salah satu bukan penyederhanaan: tanpa sql_display client
// kembali melihat $1, dan tanpa sql eksekusi kehilangan parameterisasi.
func TestAskReturnsUnmaskedSQL(t *testing.T) {
	cat := loadCatalog(t)
	fake := &fakeLLM{content: priorIntentJSON}
	h := NewRouterFull(cat, fake, "", "", "")

	code, payload := postJSON(t, h, "/api/v1/ask", `{
		"question": "cell availability per site desember 2023",
		"prior_intent": `+priorIntentJSON+`
	}`)
	if code != http.StatusOK {
		t.Fatalf("status = %d, mau 200. body: %+v", code, payload)
	}

	sql, _ := payload["sql"].(string)
	display, _ := payload["sql_display"].(string)

	if display == "" {
		t.Fatal("sql_display kosong — client akan kembali melihat $1")
	}
	if !strings.Contains(sql, "$1") {
		t.Errorf("sql yang dieksekusi kehilangan parameterisasi:\n%s", sql)
	}
	assertNoPlaceholders(t, display)

	// Nilai yang tadinya jadi $1/$2/$3 harus benar-benar terlihat.
	for _, want := range []string{"'2023-12-01'", "'2023-12-31'", "'PUMA'"} {
		if !strings.Contains(display, want) {
			t.Errorf("sql_display tidak memuat %s:\n%s", want, display)
		}
	}
}

// TestRenderReturnsUnmaskedSQL menutup jalur kedua yang dipakai frontend:
// setiap kali user mengubah intent di editor, SQL datang dari /render — kalau
// endpoint itu lupa sql_display, tampilan berbalik ke $1 di tengah sesi.
func TestRenderReturnsUnmaskedSQL(t *testing.T) {
	cat := loadCatalog(t)
	h := NewRouterFull(cat, &fakeLLM{}, "", "", "")

	code, payload := postJSON(t, h, "/api/v1/render", `{"intent": {
		"metrics": ["cell_availability"],
		"dimensions": ["site"],
		"time_grain": "day",
		"date_from": "2023-12-01",
		"date_to": "2023-12-31",
		"filters": [{"field": "site_id", "operator": "in", "values": ["SNS110", "UPD077"]}]
	}}`)
	if code != http.StatusOK {
		t.Fatalf("status = %d, mau 200. body: %+v", code, payload)
	}

	display, _ := payload["sql_display"].(string)
	if display == "" {
		t.Fatal("/render tidak mengembalikan sql_display")
	}
	assertNoPlaceholders(t, display)

	// Operator IN memakai ARRAY[$3, $4] — kedua nilainya harus tersisip.
	for _, want := range []string{"'SNS110'", "'UPD077'"} {
		if !strings.Contains(display, want) {
			t.Errorf("sql_display tidak memuat %s:\n%s", want, display)
		}
	}
}

// TestCatalogServesNewDimensions menjaga kontrak yang dipakai picker "Group by"
// di frontend.
//
// Kenapa lewat HTTP, bukan lewat catalog.Load: dimensi bisa ada di YAML dan
// tetap TIDAK muncul di UI kalau handler-nya menyaring atau salah meng-encode —
// pernah kejadian (field Go bocor sebagai "Label" bukan "label"). Yang harus
// benar adalah apa yang keluar dari kabel.
func TestCatalogServesNewDimensions(t *testing.T) {
	cat := loadCatalog(t)
	h := NewRouterFull(cat, &fakeLLM{}, "", "", "")

	req := httptest.NewRequest(http.MethodGet, "/api/v1/catalog", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, mau 200", rec.Code)
	}

	var payload struct {
		Dimensions map[string]struct {
			ID             string `json:"id"`
			Label          string `json:"label"`
			SelectableOnly bool   `json:"selectable_only"`
		} `json:"dimensions"`
		Filters map[string]struct {
			ID        string   `json:"id"`
			Label     string   `json:"label"`
			Operators []string `json:"operators"`
		} `json:"filters"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("respons /catalog bukan JSON yang diharapkan: %v", err)
	}

	// Dimensi group by dari network_cell (feedback client 2026-07-30).
	for _, id := range []string{"site_name", "managedelement_name", "subnetwork_name", "band", "sector", "vendor"} {
		d, ok := payload.Dimensions[id]
		if !ok {
			t.Errorf("dimensi %q tidak dikirim /catalog — picker Group by tidak akan menampilkannya", id)
			continue
		}
		// Label lewat tag json huruf kecil. Kalau kosong, encoder-nya yang salah
		// dan UI jatuh ke ID mentah.
		if d.Label == "" {
			t.Errorf("dimensi %q dikirim tanpa label", id)
		}
		if d.SelectableOnly {
			t.Errorf("dimensi %q ditandai selectable_only — akan disaring dari picker", id)
		}
	}

	for _, id := range []string{"band", "subnetwork_name", "managedelement_name", "sector", "vendor", "tech"} {
		f, ok := payload.Filters[id]
		if !ok {
			t.Errorf("filter %q tidak dikirim /catalog", id)
			continue
		}
		if f.Label == "" || len(f.Operators) == 0 {
			t.Errorf("filter %q dikirim tanpa label/operators: %+v", id, f)
		}
	}

	// cell_name HARUS tetap terkirim (frontend yang menyaringnya) tapi bertanda
	// selectable_only — kalau tandanya hilang, picker menawarkan pilihan yang
	// pasti ditolak ValidateIntent.
	if d, ok := payload.Dimensions["cell_name"]; !ok || !d.SelectableOnly {
		t.Errorf("cell_name harus terkirim dengan selectable_only=true, dapat %+v (ada=%v)", d, ok)
	}
}

// assertNoPlaceholders memastikan tidak ada $n yang tertinggal. Dicek per token
// $ + digit, bukan lewat strings.Contains("$1") saja — placeholder ke-10 ke atas
// pernah jadi sumber bug di implementasi lain.
func assertNoPlaceholders(t *testing.T, sql string) {
	t.Helper()
	for i := 0; i < len(sql)-1; i++ {
		if sql[i] == '$' && sql[i+1] >= '0' && sql[i+1] <= '9' {
			t.Errorf("sql_display masih memuat placeholder di offset %d:\n%s", i, sql)
			return
		}
	}
}
