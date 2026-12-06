package zdb

import (
	"database/sql/driver"
	"fmt"
	"strings"

	sqlite "modernc.org/sqlite"
)

// ZError installs three scalar SQL functions and relies on them inside the
// question_search_* triggers. When another process writes to the same database
// (this service, or the CLI), SQLite needs those functions to exist in *that*
// connection too, so they are registered globally with the pure-Go driver.
//
// The implementations mirror ZError's Rust code (database/question_search.rs and
// database/query_match.rs). They only feed the fuzzy-search index; a minor
// difference never affects the question data itself.

func init() {
	sqlite.MustRegisterDeterministicScalarFunction("ze_search_text", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		return compactSpacing(normalizeSearchText(asString(args))), nil
	})
	sqlite.MustRegisterDeterministicScalarFunction("ze_match_title", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		return compactSpacing(normalizeSearchText(asString(args))), nil
	})
	sqlite.MustRegisterDeterministicScalarFunction("ze_title_grams", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		return titleGrams(asString(args)), nil
	})
}

func asString(args []driver.Value) string {
	if len(args) == 0 || args[0] == nil {
		return ""
	}
	switch v := args[0].(type) {
	case string:
		return v
	case []byte:
		return string(v)
	default:
		return fmt.Sprint(v)
	}
}

// normalizeSearchText lowercases, drops zero-width characters and folds the
// full-width punctuation ZError folds.
func normalizeSearchText(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	for _, c := range text {
		switch c {
		case '\u200b', '\ufeff':
			continue
		}
		switch c {
		case '（':
			c = '('
		case '）':
			c = ')'
		case '？':
			c = '?'
		case '！':
			c = '!'
		case '，':
			c = ','
		case '：':
			c = ':'
		case '；':
			c = ';'
		}
		b.WriteString(strings.ToLower(string(c)))
	}
	return b.String()
}

// compactSpacing removes all whitespace and zero-width characters.
func compactSpacing(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	for _, c := range text {
		if c == '\u200b' || c == '\ufeff' || isSpace(c) {
			continue
		}
		b.WriteRune(c)
	}
	return b.String()
}

func isSpace(c rune) bool {
	switch c {
	case ' ', '\t', '\n', '\r', '\v', '\f', '\u00a0', '\u3000':
		return true
	}
	return false
}

// titleGrams produces the unique adjacent alphanumeric character pairs used by
// the FTS gram table, formatted as g<p1:x>x<p2:x>.
func titleGrams(text string) string {
	runes := []rune(text)
	seen := make(map[string]struct{}, len(runes))
	out := make([]string, 0, len(runes))
	for i := 0; i+1 < len(runes); i++ {
		a, b := runes[i], runes[i+1]
		if !isAlphaNum(a) || !isAlphaNum(b) {
			continue
		}
		gram := fmt.Sprintf("g%xx%x", a, b)
		if _, dup := seen[gram]; dup {
			continue
		}
		seen[gram] = struct{}{}
		out = append(out, gram)
	}
	return strings.Join(out, " ")
}

// isAlphaNum approximates Rust's char::is_alphanumeric for the scripts ZError
// handles (Latin, CJK, digits).
func isAlphaNum(c rune) bool {
	if c >= '0' && c <= '9' {
		return true
	}
	if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
		return true
	}
	// CJK unified ideographs, kana and hangul are alphanumeric in Rust.
	switch {
	case c >= 0x3040 && c <= 0x30FF: // kana
		return true
	case c >= 0x3400 && c <= 0x4DBF: // CJK ext A
		return true
	case c >= 0x4E00 && c <= 0x9FFF: // CJK unified
		return true
	case c >= 0xF900 && c <= 0xFAFF: // CJK compatibility
		return true
	case c >= 0xAC00 && c <= 0xD7AF: // hangul
		return true
	case c >= 0x20000 && c <= 0x2FA1F: // CJK ext B+
		return true
	}
	return false
}
