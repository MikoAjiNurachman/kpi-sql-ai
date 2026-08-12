package catalog_test

import (
	"os"
	"path/filepath"
	"testing"

	"kpi-sql-ai/backend/internal/catalog"
)

// TestLoadRealCatalog loads the actual catalog YAML files from the repo.
func TestLoadRealCatalog(t *testing.T) {
	dir := filepath.Join("..", "..", "catalog")

	cat, err := catalog.Load(dir)
	if err != nil {
		t.Fatalf("catalog load failed: %v", err)
	}

	if len(cat.Metrics) == 0 {
		t.Error("expected at least some metrics in catalog")
	}
	if len(cat.Tables) == 0 {
		t.Error("expected tables in catalog")
	}
	if len(cat.Dimensions) == 0 {
		t.Error("expected dimensions in catalog")
	}
	if len(cat.Filters) == 0 {
		t.Error("expected filters in catalog")
	}

	t.Logf("Catalog loaded: %d metrics, %d tables, %d dimensions, %d filters",
		len(cat.Metrics), len(cat.Tables), len(cat.Dimensions), len(cat.Filters))
}

// TestLoadInvalidMetricID tests that duplicate metric IDs cause a hard failure.
func TestLoadInvalidMetricID(t *testing.T) {
	dir := t.TempDir()

	// Write tables.yaml
	tablesYAML := `tables:
  - id: meas_4g_daily
    sql: r11.meas_4g_daily
    alias: m
    time_column: m.date
    time_type: date
    grains: [day, week, month]
`
	if err := os.WriteFile(filepath.Join(dir, "tables.yaml"), []byte(tablesYAML), 0644); err != nil {
		t.Fatalf("write tables.yaml: %v", err)
	}

	// Write empty joins/dimensions/filters.
	for _, name := range []string{"joins.yaml", "dimensions.yaml", "filters.yaml"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name+": []"), 0644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	// Create metrics dir with duplicate IDs.
	metricsDir := filepath.Join(dir, "metrics")
	os.MkdirAll(metricsDir, 0755)

	metricYAML := `metrics:
  - id: cssr
    label: CSSR
    aliases: ["cssr"]
    category: accessibility
    table: meas_4g_daily
    kind: ratio
    unit: percent
    numerator:
      op: sum
      terms: [num_rrc_setup_sr]
    denominator:
      op: sum
      terms: [denum_rrc_setup_sr]
  - id: cssr
    label: CSSR Duplicate
    aliases: ["cssr-dup"]
    category: accessibility
    table: meas_4g_daily
    kind: ratio
    unit: percent
    numerator:
      op: sum
      terms: [num_rrc_setup_sr]
    denominator:
      op: sum
      terms: [denum_rrc_setup_sr]
`
	if err := os.WriteFile(filepath.Join(metricsDir, "test.yaml"), []byte(metricYAML), 0644); err != nil {
		t.Fatalf("write test.yaml: %v", err)
	}

	_, err := catalog.Load(dir)
	if err == nil {
		t.Fatal("expected error for duplicate metric ID, got nil")
	}
	t.Logf("Correctly rejected duplicate ID: %v", err)
}

// TestLoadInvalidTableRef tests that referencing a non-existent table fails.
func TestLoadInvalidTableRef(t *testing.T) {
	dir := t.TempDir()

	tablesYAML := `tables:
  - id: meas_4g_daily
    sql: r11.meas_4g_daily
    alias: m
    time_column: m.date
    time_type: date
    grains: [day, week, month]
`
	if err := os.WriteFile(filepath.Join(dir, "tables.yaml"), []byte(tablesYAML), 0644); err != nil {
		t.Fatalf("write tables.yaml: %v", err)
	}

	for _, name := range []string{"joins.yaml", "dimensions.yaml", "filters.yaml"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name+": []"), 0644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	metricsDir := filepath.Join(dir, "metrics")
	os.MkdirAll(metricsDir, 0755)

	metricYAML := `metrics:
  - id: cssr
    label: CSSR
    aliases: ["cssr"]
    category: accessibility
    table: nonexistent_table
    kind: ratio
    unit: percent
    numerator:
      op: sum
      terms: [num_rrc_setup_sr]
    denominator:
      op: sum
      terms: [denum_rrc_setup_sr]
`
	if err := os.WriteFile(filepath.Join(metricsDir, "test.yaml"), []byte(metricYAML), 0644); err != nil {
		t.Fatalf("write test.yaml: %v", err)
	}

	_, err := catalog.Load(dir)
	if err == nil {
		t.Fatal("expected error for invalid table reference, got nil")
	}
	t.Logf("Correctly rejected invalid table ref: %v", err)
}

// TestLoadInvalidRatio tests that ratio without numerator/denominator fails.
func TestLoadInvalidRatio(t *testing.T) {
	dir := t.TempDir()

	tablesYAML := `tables:
  - id: meas_4g_daily
    sql: r11.meas_4g_daily
    alias: m
    time_column: m.date
    time_type: date
    grains: [day, week, month]
`
	if err := os.WriteFile(filepath.Join(dir, "tables.yaml"), []byte(tablesYAML), 0644); err != nil {
		t.Fatalf("write tables.yaml: %v", err)
	}

	for _, name := range []string{"joins.yaml", "dimensions.yaml", "filters.yaml"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name+": []"), 0644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	metricsDir := filepath.Join(dir, "metrics")
	os.MkdirAll(metricsDir, 0755)

	metricYAML := `metrics:
  - id: cssr
    label: CSSR
    aliases: ["cssr"]
    category: accessibility
    table: meas_4g_daily
    kind: ratio
    unit: percent
`
	if err := os.WriteFile(filepath.Join(metricsDir, "test.yaml"), []byte(metricYAML), 0644); err != nil {
		t.Fatalf("write test.yaml: %v", err)
	}

	_, err := catalog.Load(dir)
	if err == nil {
		t.Fatal("expected error for ratio without numerator/denominator, got nil")
	}
	t.Logf("Correctly rejected invalid ratio: %v", err)
}

// TestLoadInvalidGauge tests that gauge with invalid agg fails.
func TestLoadInvalidGauge(t *testing.T) {
	dir := t.TempDir()

	tablesYAML := `tables:
  - id: meas_4g_daily
    sql: r11.meas_4g_daily
    alias: m
    time_column: m.date
    time_type: date
    grains: [day, week, month]
`
	if err := os.WriteFile(filepath.Join(dir, "tables.yaml"), []byte(tablesYAML), 0644); err != nil {
		t.Fatalf("write tables.yaml: %v", err)
	}

	for _, name := range []string{"joins.yaml", "dimensions.yaml", "filters.yaml"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name+": []"), 0644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	metricsDir := filepath.Join(dir, "metrics")
	os.MkdirAll(metricsDir, 0755)

	metricYAML := `metrics:
  - id: throughput
    label: Throughput
    aliases: ["throughput"]
    category: quality
    table: meas_4g_daily
    kind: gauge
    unit: kbps
    agg: median
    column: user_dl_throughput_kbps
`
	if err := os.WriteFile(filepath.Join(metricsDir, "test.yaml"), []byte(metricYAML), 0644); err != nil {
		t.Fatalf("write test.yaml: %v", err)
	}

	_, err := catalog.Load(dir)
	if err == nil {
		t.Fatal("expected error for gauge with invalid agg, got nil")
	}
	t.Logf("Correctly rejected invalid gauge agg: %v", err)
}

// TestAliasIndex tests the reverse lookup from alias to metric ID.
func TestAliasIndex(t *testing.T) {
	dir := t.TempDir()

	tablesYAML := `tables:
  - id: meas_4g_daily
    sql: r11.meas_4g_daily
    alias: m
    time_column: m.date
    time_type: date
    grains: [day, week, month]
`
	if err := os.WriteFile(filepath.Join(dir, "tables.yaml"), []byte(tablesYAML), 0644); err != nil {
		t.Fatalf("write tables.yaml: %v", err)
	}

	for _, name := range []string{"joins.yaml", "dimensions.yaml", "filters.yaml"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name+": []"), 0644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	metricsDir := filepath.Join(dir, "metrics")
	os.MkdirAll(metricsDir, 0755)

	metricYAML := `metrics:
  - id: cssr
    label: CSSR
    aliases: ["cssr", "call setup success rate", "csr"]
    category: accessibility
    table: meas_4g_daily
    kind: ratio
    unit: percent
    numerator:
      op: sum
      terms: [num_rrc_setup_sr]
    denominator:
      op: sum
      terms: [denum_rrc_setup_sr]
`
	if err := os.WriteFile(filepath.Join(metricsDir, "test.yaml"), []byte(metricYAML), 0644); err != nil {
		t.Fatalf("write test.yaml: %v", err)
	}

	cat, err := catalog.Load(dir)
	if err != nil {
		t.Fatalf("catalog load: %v", err)
	}

	tests := []struct {
		alias string
		want  string
		ok    bool
	}{
		{"cssr", "cssr", true},
		{"CSSR", "cssr", true}, // case insensitive
		{"call setup success rate", "cssr", true},
		{"csr", "cssr", true},
		{"nonexistent", "", false},
	}

	for _, tt := range tests {
		id, ok := cat.FindMetricByAlias(tt.alias)
		if ok != tt.ok {
			t.Errorf("FindMetricByAlias(%q): got ok=%v, want %v", tt.alias, ok, tt.ok)
			continue
		}
		if ok && id != tt.want {
			t.Errorf("FindMetricByAlias(%q): got %q, want %q", tt.alias, id, tt.want)
		}
	}
}
