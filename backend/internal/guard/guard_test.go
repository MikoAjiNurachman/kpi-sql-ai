package guard_test

import (
	"os"
	"testing"

	"kpi-sql-ai/backend/internal/catalog"
	"kpi-sql-ai/backend/internal/guard"
	"kpi-sql-ai/backend/internal/planner"
)

// TestValidateSQL_RejectsInjection tests that SQL injection attempts are rejected.
func TestValidateSQL_RejectsInjection(t *testing.T) {
	tests := []struct {
		name    string
		sql     string
		wantErr bool
	}{
		{
			name:    "valid select",
			sql:     "SELECT 1",
			wantErr: false,
		},
		{
			name:    "valid select with from",
			sql:     "SELECT m.date, n.site_id FROM r11.meas_4g_daily m JOIN network_cell n ON m.network_cell_id = n.id WHERE m.date BETWEEN $1 AND $2",
			wantErr: false,
		},
		{
			name:    "semicolon injection",
			sql:     "SELECT 1; DROP TABLE users;",
			wantErr: true,
		},
		{
			name:    "drop table injection",
			sql:     "DROP TABLE meas_4g_daily",
			wantErr: true,
		},
		{
			name:    "delete injection",
			sql:     "DELETE FROM r11.meas_4g_daily WHERE date > '2023-01-01'",
			wantErr: true,
		},
		{
			name:    "update injection",
			sql:     "UPDATE r11.meas_4g_daily SET value = 999",
			wantErr: true,
		},
		{
			name:    "insert injection",
			sql:     "INSERT INTO r11.meas_4g_daily (date) VALUES ('2023-01-01')",
			wantErr: true,
		},
		{
			name:    "alter table injection",
			sql:     "ALTER TABLE r11.meas_4g_daily ADD COLUMN fake_col TEXT",
			wantErr: true,
		},
		{
			name:    "create table injection",
			sql:     "CREATE TABLE evil (id INT)",
			wantErr: true,
		},
		{
			name:    "truncate injection",
			sql:     "TRUNCATE r11.meas_4g_daily",
			wantErr: true,
		},
		{
			name:    "execute injection",
			sql:     "EXEC xp_cmdshell 'dir'",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := guard.ValidateSQL(tt.sql)
			if tt.wantErr && err == nil {
				t.Errorf("ValidateSQL(%q): expected error but got none", tt.sql)
			}
			if !tt.wantErr && err != nil {
				t.Errorf("ValidateSQL(%q): unexpected error: %v", tt.sql, err)
			}
		})
	}
}

// TestValidateDateRange tests date range validation.
func TestValidateDateRange(t *testing.T) {
	dir := t.TempDir()

	// Create minimal catalog for testing.
	tablesYAML := `tables:
  - id: meas_4g_daily
    sql: r11.meas_4g_daily
    alias: m
    time_column: m.date
    time_type: date
    grains: [day, week, month]
`
	if err := writeTempFile(dir, "tables.yaml", tablesYAML); err != nil {
		t.Fatalf("write tables.yaml: %v", err)
	}

	for _, name := range []string{"joins.yaml", "dimensions.yaml", "filters.yaml"} {
		content := name + ": []"
		if err := writeTempFile(dir, name, content); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	metricsDir := dir + "/metrics"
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
`
	if err := writeTempFile(metricsDir, "test.yaml", metricYAML); err != nil {
		t.Fatalf("write test.yaml: %v", err)
	}

	cat, err := catalog.Load(dir)
	if err != nil {
		t.Fatalf("catalog load: %v", err)
	}

	tests := []struct {
		name      string
		dateFrom  string
		dateTo    string
		grain     string
		wantErr   bool
	}{
		{
			name:      "valid day range (30 days)",
			dateFrom:  "2023-12-01",
			dateTo:    "2023-12-31",
			grain:     "day",
			wantErr:   false,
		},
		{
			name:      "valid week range (4 weeks)",
			dateFrom:  "2023-12-01",
			dateTo:    "2023-12-31",
			grain:     "week",
			wantErr:   false,
		},
		{
			name:      "valid month range (3 months)",
			dateFrom:  "2023-10-01",
			dateTo:    "2024-01-01",
			grain:     "month",
			wantErr:   false,
		},
		{
			name:      "too wide day range (100 days)",
			dateFrom:  "2023-09-01",
			dateTo:    "2024-01-01",
			grain:     "day",
			wantErr:   true,
		},
		{
			name:      "too wide week range (52 weeks)",
			dateFrom:  "2023-01-01",
			dateTo:    "2024-01-01",
			grain:     "week",
			wantErr:   true,
		},
		{
			name:      "invalid date format",
			dateFrom:  "not-a-date",
			dateTo:    "2023-12-31",
			grain:     "day",
			wantErr:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := guard.ValidateDateRange(tt.dateFrom, tt.dateTo, tt.grain, "", cat)
			if tt.wantErr && err == nil {
				t.Errorf("ValidateDateRange(%s, %s, %s): expected error but got none",
					tt.dateFrom, tt.dateTo, tt.grain)
			}
			if !tt.wantErr && err != nil {
				t.Errorf("ValidateDateRange(%s, %s, %s): unexpected error: %v",
					tt.dateFrom, tt.dateTo, tt.grain, err)
			}
		})
	}
}

// TestInjectSafety tests that safety limits are applied correctly.
func TestInjectSafety(t *testing.T) {
	dir := t.TempDir()

	tablesYAML := `tables:
  - id: meas_4g_daily
    sql: r11.meas_4g_daily
    alias: m
    time_column: m.date
    time_type: date
    grains: [day, week, month]
`
	if err := writeTempFile(dir, "tables.yaml", tablesYAML); err != nil {
		t.Fatalf("write tables.yaml: %v", err)
	}

	for _, name := range []string{"joins.yaml", "dimensions.yaml", "filters.yaml"} {
		content := name + ": []"
		if err := writeTempFile(dir, name, content); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	metricsDir := dir + "/metrics"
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
`
	if err := writeTempFile(metricsDir, "test.yaml", metricYAML); err != nil {
		t.Fatalf("write test.yaml: %v", err)
	}

	cat, err := catalog.Load(dir)
	if err != nil {
		t.Fatalf("catalog load: %v", err)
	}

	tests := []struct {
		name          string
		intent        planner.QueryIntent
		wantLimit     int
		wantWarnings  bool
	}{
		{
			name: "zero limit gets default 5000",
			intent: planner.QueryIntent{
				Metrics:    []string{"cssr"},
				DateFrom:   "2023-12-01",
				DateTo:     "2023-12-31",
				TimeGrain:  "day",
			},
			wantLimit:    5000,
			wantWarnings: true,
		},
		{
			name: "explicit limit preserved",
			intent: planner.QueryIntent{
				Metrics:    []string{"cssr"},
				Limit:      100,
				DateFrom:   "2023-12-01",
				DateTo:     "2023-12-31",
				TimeGrain:  "day",
			},
			wantLimit:    100,
			wantWarnings: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			intent, warnings := guard.InjectSafety(tt.intent, cat)

			if intent.Limit != tt.wantLimit {
				t.Errorf("InjectSafety limit: got %d, want %d", intent.Limit, tt.wantLimit)
			}

			hasWarnings := len(warnings) > 0
			if tt.wantWarnings && !hasWarnings {
				t.Error("InjectSafety: expected warnings but got none")
			}
			if !tt.wantWarnings && hasWarnings {
				t.Errorf("InjectSafety: unexpected warnings: %v", warnings)
			}
		})
	}
}

// TestCheckCost tests the EXPLAIN cost gate.
func TestCheckCost(t *testing.T) {
	tests := []struct {
		name        string
		totalCost   float64
		threshold   float64
		wantErr     bool
	}{
		{
			name:      "cost within threshold",
			totalCost: 1e6,
			threshold: 5e7,
			wantErr:   false,
		},
		{
			name:      "cost at threshold",
			totalCost: 5e7,
			threshold: 5e7,
			wantErr:   false, // exactly at threshold is OK
		},
		{
			name:      "cost exceeds threshold",
			totalCost: 1e8,
			threshold: 5e7,
			wantErr:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := &guard.ExplainResult{TotalCost: tt.totalCost}
			err := guard.CheckCost(result, tt.threshold)

			if tt.wantErr && err == nil {
				t.Errorf("CheckCost(cost=%.0f, threshold=%.0f): expected error but got none",
					tt.totalCost, tt.threshold)
			}
			if !tt.wantErr && err != nil {
				t.Errorf("CheckCost(cost=%.0f, threshold=%.0f): unexpected error: %v",
					tt.totalCost, tt.threshold, err)
			}
		})
	}
}

// Helper to write temp files.
func writeTempFile(dir, name, content string) error {
	path := dir + "/" + name
	return os.WriteFile(path, []byte(content), 0644)
}
