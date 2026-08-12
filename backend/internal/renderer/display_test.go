package renderer

import (
	"testing"
)

func TestReplacePlaceholders(t *testing.T) {
	tests := []struct {
		name     string
		sql      string
		args     []any
		expected string
	}{
		{
			name:     "no placeholders",
			sql:      "SELECT 1",
			args:     nil,
			expected: "SELECT 1",
		},
		{
			name:     "date range",
			sql:      "WHERE m.date BETWEEN $1 AND $2",
			args:     []any{"2023-12-01", "2023-12-31"},
			expected: "WHERE m.date BETWEEN '2023-12-01' AND '2023-12-31'",
		},
		{
			name:     "single quote in value",
			sql:      "WHERE n.site_id = $1",
			args:     []any{"O'Brien"},
			expected: "WHERE n.site_id = 'O''Brien'",
		},
		{
			name:     "multiple single quotes",
			sql:      "WHERE n.cell_name = $1",
			args:     []any{"it's a 'test'"},
			expected: "WHERE n.cell_name = 'it''s a ''test'''",
		},
		{
			name:     "in operator with multiple values",
			sql:      "WHERE n.subnetwork_name = any(ARRAY[$1, $2])",
			args:     []any{"SN001", "SN002"},
			expected: "WHERE n.subnetwork_name = any(ARRAY['SN001', 'SN002'])",
		},
		{
			name:     "not_in operator",
			sql:      "WHERE n.site_id <> all(ARRAY[$1, $2])",
			args:     []any{"bad1", "bad2"},
			expected: "WHERE n.site_id <> all(ARRAY['bad1', 'bad2'])",
		},
		{
			name:     "nil value",
			sql:      "SELECT $1",
			args:     []any{nil},
			expected: "SELECT NULL",
		},
		{
			name:     "boolean true",
			sql:      "WHERE active = $1",
			args:     []any{true},
			expected: "WHERE active = TRUE",
		},
		{
			name:     "boolean false",
			sql:      "WHERE active = $1",
			args:     []any{false},
			expected: "WHERE active = FALSE",
		},
		{
			name:     "integer value",
			sql:      "LIMIT $1",
			args:     []any{42},
			expected: "LIMIT 42",
		},
		{
			name:     "float value",
			sql:      "WHERE ratio > $1",
			args:     []any{0.95},
			expected: "WHERE ratio > 0.95",
		},
		{
			name:     "dollar sign not followed by digits",
			sql:      "price = $100",
			args:     nil,
			expected: "price = $100",
		},
		{
			name:     "placeholder with dollar before it — $2 still replaced",
			sql:      "WHERE name = $1 AND label = '$2'",
			args:     []any{"test", "literal"},
			expected: "WHERE name = 'test' AND label = ''literal''",
		},
		{
			name:     "out of range placeholder — leave as-is",
			sql:      "SELECT $5",
			args:     []any{"a", "b"},
			expected: "SELECT $5",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ReplacePlaceholders(tt.sql, tt.args)
			if got != tt.expected {
				t.Errorf("ReplacePlaceholders(%q, %v) = %q, want %q",
					tt.sql, tt.args, got, tt.expected)
			}
		})
	}
}

func TestEscapeSingleQuotes(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"hello", "hello"},
		{"O'Brien", "O''Brien"},
		{"it's a 'test'", "it''s a ''test''"},
		{"''", "''''"},
		{"", ""},
	}

	for _, tt := range tests {
		got := escapeSingleQuotes(tt.input)
		if got != tt.expected {
			t.Errorf("escapeSingleQuotes(%q) = %q, want %q",
				tt.input, got, tt.expected)
		}
	}
}

func TestFormatLiteral(t *testing.T) {
	tests := []struct {
		name     string
		val      any
		expected string
	}{
		{"nil", nil, "NULL"},
		{"string", "hello", "'hello'"},
		{"string with quote", "O'Brien", "'O''Brien'"},
		{"int64", int64(42), "42"},
		{"float64", float64(3.14), "3.14"},
		{"bool true", true, "TRUE"},
		{"bool false", false, "FALSE"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := formatLiteral(tt.val)
			if got != tt.expected {
				t.Errorf("formatLiteral(%v) = %q, want %q", tt.val, got, tt.expected)
			}
		})
	}
}

// TestSQLInjectionDisplay verifies that user-supplied strings cannot break
// out of the single-quoted literal in sql_display. This is a regression test
// for the client's feedback about $1 placeholders showing raw values.
func TestSQLInjectionDisplay(t *testing.T) {
	malicious := "'; DROP TABLE users; --"
	sql := ReplacePlaceholders("WHERE name = $1", []any{malicious})

	// The malicious string should be wrapped in quotes and escaped,
	// so it appears as a literal string value, not executable SQL.
	expected := `WHERE name = '''; DROP TABLE users; --'`
	if sql != expected {
		t.Errorf("malicious input not properly escaped:\ngot  %s\nwant %s", sql, expected)
	}

	// Also verify that a backslash doesn't cause issues.
	backslash := `C:\Users\test'`
	sql2 := ReplacePlaceholders("WHERE path = $1", []any{backslash})
	expected2 := `WHERE path = 'C:\Users\test'''`
	if sql2 != expected2 {
		t.Errorf("backslash input not properly escaped:\ngot  %s\nwant %s", sql2, expected2)
	}
}
