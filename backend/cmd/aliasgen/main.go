// cmd/aliasgen — Generate additional aliases for catalog metrics using LLM.
//
// Ini adalah tool offline, dijalankan SEKALI SAJA saat setup awal.
// Hasilnya disimpan ke aliases_generated di metric YAML (pisah dari aliases
// yang divalidasi SME). Retriever menggunakan keduanya; SME bisa promote/hapus.
//
// Cara pakai:
//   go run ./cmd/aliasgen --catalog-dir catalog/metrics --llm-url http://127.0.0.1:1234/v1
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"kpi-sql-ai/backend/internal/catalog"
	"kpi-sql-ai/backend/internal/llm"

	"gopkg.in/yaml.v3"
)

var (
	catalogDir = flag.String("catalog-dir", "catalog/metrics", "path to metrics YAML directory")
	llmURL     = flag.String("llm-url", "http://127.0.0.1:1234/v1", "LLM base URL")
	model      = flag.String("model", "qwen3-coder-30b-a3b", "LLM model name")
	apiKey     = flag.String("api-key", "lm-studio", "API key (optional)")
	dryRun     = flag.Bool("dry-run", false, "show what would be generated without writing files")
)

func main() {
	flag.Parse()
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)

	// Load catalog.
	cat, err := catalog.Load(*catalogDir)
	if err != nil {
		log.Fatalf("load catalog: %v", err)
	}

	log.Printf("Loaded %d metrics from %s", len(cat.Metrics), *catalogDir)

	// Configure LLM client.
	llmCfg := llm.Config{
		BaseURL:        *llmURL,
		APIKey:         *apiKey,
		Model:          *model,
		Temperature:    0.3, // slightly higher for creativity
		MaxTokens:      512,
		Timeout:        30 * time.Second,
	}

	llmClient, err := llm.New(llmCfg)
	if err != nil {
		log.Fatalf("LLM client init failed: %v", err)
	}

	ctx := context.Background()

	// Generate aliases for each metric.
	for id, m := range cat.Metrics {
		log.Printf("[%s] generating aliases for %q (%d existing)...", id, m.Label, len(m.Aliases))

		generated, err := generateAliases(ctx, llmClient, m)
		if err != nil {
			log.Printf("[%s] WARNING: failed to generate aliases: %v", id, err)
			continue
		}

		log.Printf("[%s] generated %d aliases: %v", id, len(generated), generated[:min(5, len(generated))])

		if *dryRun {
			fmt.Printf("\n--- %s (%s) ---\nExisting: %v\nGenerated:\n", id, m.Label, m.Aliases)
			for _, a := range generated {
				fmt.Printf("  - %s\n", a)
			}
			continue
		}

		// Append to aliases_generated in the YAML file.
		if err := appendAliasesToYAML(*catalogDir, id, generated); err != nil {
			log.Printf("[%s] WARNING: failed to write aliases: %v", id, err)
		} else {
			log.Printf("[%s] ✅ aliases written", id)
		}

		// Small delay to avoid rate limiting.
		time.Sleep(500 * time.Millisecond)
	}

	log.Println("\nAlias generation complete.")
}

func generateAliases(ctx context.Context, client llm.Client, m catalog.Metric) ([]string, error) {
	prompt := fmt.Sprintf(`Generate 8 additional aliases for the metric "%s" (ID: %s).

Current aliases: %v

Rules:
- Mix Bahasa Indonesia dan Inggris.
- Sertakan singkatan lapangan yang umum dipakai engineer telco.
- Variasikan format: "per CSSR", "CSSR per site", "success rate call".
- Jangan duplikat alias yang sudah ada.
- Fokus pada konteks KPI network (4G RAN, VoLTE).

Output HARUS JSON array string. Contoh: ["cssr","call setup success rate","setup success"].`,
		m.Label, m.ID, m.Aliases)

	req := llm.Request{
		System: "You are a telco KPI expert. Generate metric aliases in Indonesian and English.",
		Messages: []llm.Message{
			{Role: "user", Content: prompt},
		},
	}

	resp, err := client.Complete(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("LLM call failed: %w", err)
	}

	// Parse JSON array from response.
	var aliases []string
	content := strings.TrimSpace(resp.Content)

	// Try to extract JSON array from the response.
	startIdx := strings.Index(content, "[")
	endIdx := strings.LastIndex(content, "]")
	if startIdx >= 0 && endIdx > startIdx {
		jsonStr := content[startIdx : endIdx+1]
		if err := json.Unmarshal([]byte(jsonStr), &aliases); err != nil {
			return nil, fmt.Errorf("unmarshal aliases: %w (raw: %s)", err, jsonStr)
		}
	} else {
		return nil, fmt.Errorf("no JSON array found in response")
	}

	// Deduplicate and clean.
	seen := make(map[string]bool)
	var unique []string
	for _, a := range aliases {
		a = strings.TrimSpace(strings.ToLower(a))
		if a != "" && !seen[a] {
			seen[a] = true
			unique = append(unique, a)
		}
	}

	return unique, nil
}

// appendAliasesToYAML reads the YAML file containing the metric and appends aliases_generated.
func appendAliasesToYAML(metricsDir, metricID string, newAliases []string) error {
	// Find the YAML file containing this metric ID.
	files, err := filepath.Glob(filepath.Join(metricsDir, "*.yaml"))
	if err != nil {
		return fmt.Errorf("glob files: %w", err)
	}

	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}

		// Check if this file contains the metric.
		var doc struct {
			Metrics []catalog.Metric `yaml:"metrics"`
		}
		if err := yaml.Unmarshal(data, &doc); err != nil {
			continue
		}

		found := false
		for i, m := range doc.Metrics {
			if m.ID == metricID {
				// Append new aliases.
				doc.Metrics[i].AliasGen = append(m.AliasGen, newAliases...)
				found = true
				break
			}
		}

		if !found {
			continue
		}

		// Write back the file with new aliases_generated.
		outData, err := yaml.Marshal(doc)
		if err != nil {
			return fmt.Errorf("marshal updated YAML: %w", err)
		}

		if err := os.WriteFile(f, outData, 0644); err != nil {
			return fmt.Errorf("write file: %w", err)
		}

		log.Printf("Updated aliases_generated in %s for metric %s", f, metricID)
		return nil
	}

	return fmt.Errorf("metric %s not found in any YAML file", metricID)
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
