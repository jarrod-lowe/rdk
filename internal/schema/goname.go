package schema

import "strings"

// GoName is a resource's name, or another name with dashes, as an exported name in Go:
// IndexMail for index-mail. Two names can come to one.
func GoName(name string) string {
	var b strings.Builder
	for _, word := range strings.FieldsFunc(name, func(r rune) bool { return r == '-' || r == '_' }) {
		b.WriteString(strings.ToUpper(word[:1]) + word[1:])
	}
	return b.String()
}
