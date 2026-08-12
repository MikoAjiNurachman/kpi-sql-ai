package renderer

import (	"fmt"
	"strconv"
	"strings"
)

// ReplacePlaceholders replaces $1, $2, … placeholders in sql with their
// literal values from args. The returned string is SAFE FOR DISPLAY ONLY —
// it must NEVER be executed against a database.
//
// String values are single-quoted and any internal single quotes are escaped
// by doubling them ('' → \x27\x27). Numbers, booleans and nulls are inserted
// verbatim because they cannot carry injection risk in this context.
func ReplacePlaceholders(sql string, args []any) string {
	// Fast path: no placeholders at all.
	if !strings.ContainsRune(sql, '$') {
		return sql
	}

	var sb strings.Builder
	rest := sql
	argIdx := 0 // 1-based index matching $N in the SQL

	for {
		idx := strings.Index(rest, "$")
		if idx < 0 {
			sb.WriteString(rest)
			break
		}

		// Write everything before the $.
		sb.WriteString(rest[:idx])
		rest = rest[idx+1:] // skip '$'

		// Try to parse a number after '$'.
		numStr, consumed := consumeNumber(rest)
		if numStr == "" {
			// Not a placeholder — literal '$', write it back.
			sb.WriteString("$")
			continue
		}

		n, err := strconv.Atoi(numStr)
		if err != nil || n < 1 || n > len(args) {
			// Invalid placeholder number — leave as-is to avoid panic.
			sb.WriteString("$" + numStr)
			rest = rest[consumed:] // advance past digits so we don't re-process them
			continue
		}

		// Advance rest past the consumed digits.
		rest = rest[consumed:]
		value := args[n-1] // 0-based slice

		// Escape and format the value safely.
		sb.WriteString(formatLiteral(value))
		argIdx++
	}

	return sb.String()
}

// consumeNumber reads digits from s and returns (digits, totalConsumed).
// Returns ("", 0) if the first character is not a digit.
func consumeNumber(s string) (string, int) {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 {
		return "", 0
	}
	return s[:i], i
}

// formatLiteral converts an arg value into a SQL literal suitable for display.
func formatLiteral(v any) string {
	switch val := v.(type) {
	case nil:
		return "NULL"
	case string:
		// CRITICAL: every user-supplied string MUST be single-quoted and
		// have internal quotes escaped by doubling ('' → \x27\x27). This
		// prevents the display SQL from breaking syntactically when a value
		// contains an apostrophe (e.g. O'Brien).
		return "'" + escapeSingleQuotes(val) + "'"
	case int, int8, int16, int32, int64:
		return fmt.Sprintf("%d", v)
	case uint, uint8, uint16, uint32, uint64:
		return fmt.Sprintf("%d", v)
	case float32, float64:
		return fmt.Sprintf("%v", v)
	case bool:
		if val {
			return "TRUE"
		}
		return "FALSE"
	default:
		// Fallback for unexpected types — use string representation wrapped
		// in quotes to stay safe.
		s := fmt.Sprintf("%v", v)
		return "'" + escapeSingleQuotes(s) + "'"
	}
}

// escapeSingleQuotes doubles every single quote so the value can safely sit
// inside a SQL string literal. Example: O'Brien → O''Brien.
func escapeSingleQuotes(s string) string {
	var sb strings.Builder
	sb.Grow(len(s) + 1) // optimistic: at most one extra char per input byte
	for i := 0; i < len(s); i++ {
		if s[i] == '\'' {
			sb.WriteString("''")
		} else {
			sb.WriteByte(s[i])
		}
	}
	return sb.String()
}
