package openapi

import (
	"strings"
	"unicode"
)

// GoName makes an exported name in Go of a name in a document: each letter or digit that
// begins a word becomes a capital, and everything else but letters and digits goes, so
// that thread_id, thread-id and threadId are ThreadId. It is "" if nothing is left, or if
// the name has letters that are not ASCII, whose capitals are not certain.
func GoName(name string) string {
	var b strings.Builder
	start := true
	for _, c := range name {
		switch {
		case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9':
			if b.Len() == 0 && c >= '0' && c <= '9' {
				b.WriteByte('N') // a name cannot begin with a digit
			}
			if start {
				c = unicode.ToUpper(c)
			}
			b.WriteRune(c)
			start = false
		case c > unicode.MaxASCII:
			return ""
		default:
			start = true
		}
	}
	return b.String()
}
