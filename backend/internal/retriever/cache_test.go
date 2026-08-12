package retriever

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// Dua bug yang keduanya TIDAK memunculkan error apa pun saat terjadi — retrieval
// tetap mengembalikan hasil, cuma hasilnya lebih buruk. Test ini yang membuat
// keduanya berisik.

// writeCache menulis file cache dengan isi apa pun yang diminta test.
func writeCache(t *testing.T, dir string, text map[string]string, vecs map[string][]float32) string {
	t.Helper()
	path := filepath.Join(dir, "embeddings.json")
	data, err := json.Marshal(map[string]any{
		"embeddings": vecs,
		"text_index": text,
	})
	if err != nil {
		t.Fatalf("marshal cache: %v", err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("tulis cache: %v", err)
	}
	return path
}

// TestCacheBasiDitolak adalah inti dari perbaikan 2026-07-30.
//
// Sebelumnya loadCache menyetel hasEmbedding = true begitu file terbaca, dan
// EnsureEmbeddings pulang lebih awal karena flag itu. Jadi 5 dimensi + 6 filter
// network_cell yang baru ditambahkan TIDAK PERNAH dapat embedding: cache lama
// berisi 20 item, catalog 29, dan tidak ada satu pun log yang mengeluh.
func TestCacheBasiDitolak(t *testing.T) {
	cat := loadCatalog(t)

	// Bangun text index asli dulu untuk dipakai sebagai bahan cache "sehat".
	ref := New(cat, filepath.Join(t.TempDir(), "kosong.json"))
	if len(ref.textIndex) == 0 {
		t.Fatal("text index kosong — catalog tidak termuat")
	}

	vecSehat := func() map[string][]float32 {
		v := make(map[string][]float32, len(ref.textIndex))
		for id := range ref.textIndex {
			v[id] = []float32{0.1, 0.2, 0.3}
		}
		return v
	}
	textSehat := func() map[string]string {
		m := make(map[string]string, len(ref.textIndex))
		for id, s := range ref.textIndex {
			m[id] = s
		}
		return m
	}

	// Kontrol: cache yang benar-benar cocok HARUS dipakai. Tanpa cek ini,
	// test-test di bawah bisa lulus hanya karena cache selalu ditolak.
	t.Run("cache cocok dipakai", func(t *testing.T) {
		path := writeCache(t, t.TempDir(), textSehat(), vecSehat())
		r := New(cat, path)
		if !r.hasEmbedding {
			t.Error("cache yang cocok justru ditolak")
		}
	})

	t.Run("item baru belum punya embedding", func(t *testing.T) {
		text, vecs := textSehat(), vecSehat()
		// Simulasikan cache yang dibuat SEBELUM dimensi band ditambahkan.
		delete(text, "band")
		delete(vecs, "band")

		r := New(cat, writeCache(t, t.TempDir(), text, vecs))
		if r.hasEmbedding {
			t.Error("cache tanpa item `band` diterima — dimensi baru akan buta terhadap embedding")
		}
	})

	t.Run("alias diedit", func(t *testing.T) {
		text, vecs := textSehat(), vecSehat()
		// Persis kasus 2026-07-30: alias "sector"/"per sector" dicabut dari
		// dimensi `cell`. Jumlah itemnya tidak berubah, jadi cek berbasis
		// hitungan saja tidak akan menangkap ini.
		text["cell"] = text["cell"] + " sector per sector"

		r := New(cat, writeCache(t, t.TempDir(), text, vecs))
		if r.hasEmbedding {
			t.Error("cache dengan teks `cell` yang basi diterima — vektor lama masih memuat alias yang sudah dicabut")
		}
	})

	t.Run("item sudah dihapus dari catalog", func(t *testing.T) {
		text, vecs := textSehat(), vecSehat()
		text["metric_yang_sudah_dihapus"] = "Metric Hantu"
		vecs["metric_yang_sudah_dihapus"] = []float32{0.9, 0.9, 0.9}

		r := New(cat, writeCache(t, t.TempDir(), text, vecs))
		if r.hasEmbedding {
			t.Error("cache dengan ID mati diterima — embeddingSearch akan terus menawarkan ID yang tidak ada di catalog")
		}
	})

	t.Run("vektor kosong", func(t *testing.T) {
		text, vecs := textSehat(), vecSehat()
		vecs["cssr"] = nil

		r := New(cat, writeCache(t, t.TempDir(), text, vecs))
		if r.hasEmbedding {
			t.Error("cache dengan vektor kosong diterima")
		}
	})
}

// TestIDKembarPunyaSemuaTipe menjaga perbaikan tabrakan ID.
//
// `region`, `cell`, `band`, `sector`, `vendor`, dan `subnetwork_name` ada
// sebagai dimensi DAN filter. Karena index-nya dikunci per ID dan filter dimuat
// terakhir, versi sebelumnya selalu melabeli ID kembar sebagai "filter" saja —
// dimensinya tidak pernah bisa keluar dari jalur embedding, jadi tidak pernah
// kena boost cross-method dan sistematis kalah peringkat.
func TestIDKembarPunyaSemuaTipe(t *testing.T) {
	cat := loadCatalog(t)
	r := New(cat, filepath.Join(t.TempDir(), "kosong.json"))

	for _, id := range []string{"region", "cell", "band", "sector", "vendor", "subnetwork_name", "managedelement_name"} {
		_, adaDim := cat.DimensionByID(id)
		_, adaFilter := cat.FilterByID(id)
		if !adaDim || !adaFilter {
			t.Fatalf("prasyarat test berubah: %q dimensi=%v filter=%v — perbarui daftar ID kembar", id, adaDim, adaFilter)
		}

		types := r.itemTypes[id]
		if !punya(types, "dimension") || !punya(types, "filter") {
			t.Errorf("itemTypes[%q] = %v, mau memuat dimension DAN filter", id, types)
		}
	}

	// ID kembar tidak boleh masuk daftar batch dua kali — dulu begitu, dan teks
	// yang sama di-embed dua kali setiap cache dibangun.
	lihat := make(map[string]int, len(r.orderedIDs))
	for _, id := range r.orderedIDs {
		lihat[id]++
	}
	for id, n := range lihat {
		if n > 1 {
			t.Errorf("orderedIDs memuat %q %d kali — item ini di-embed berulang", id, n)
		}
	}
	if len(r.orderedIDs) != len(r.textIndex) {
		t.Errorf("orderedIDs (%d) tidak sepanjang textIndex (%d)", len(r.orderedIDs), len(r.textIndex))
	}
}

func punya(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}
