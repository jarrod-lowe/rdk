package schema

import "strings"

// transliterations maps accented Latin letters (Latin-1 and Latin Extended-A)
// to plain ASCII, so "café" becomes "cafe" rather than "caf". Standard library
// only: there is no Unicode normalisation here, just a table, plus skipping
// combining marks so a decomposed "e\u0301" gives the same answer.
var transliterations = func() map[rune]string {
	m := map[rune]string{}
	for base, letters := range map[string]string{
		"a": "àáâãäåāăą", "c": "çćĉċč", "d": "ďđð", "e": "èéêëēĕėęě",
		"g": "ĝğġģ", "h": "ĥħ", "i": "ìíîïĩīĭįı", "j": "ĵ", "k": "ķ",
		"l": "ĺļľŀł", "n": "ñńņňŉ", "o": "òóôõöøōŏő", "r": "ŕŗř",
		"s": "śŝşš", "t": "ţťŧ", "u": "ùúûüũūŭůűų", "w": "ŵ",
		"y": "ýÿŷ", "z": "źżž",
		"ss": "ß", "ae": "æ", "oe": "œ", "th": "þ",
	} {
		for _, r := range letters {
			m[r] = base
		}
	}
	return m
}()

// ResourceSlug turns any text, such as a directory name or a rejected name,
// into one that follows the resource-name rule: lowercase ASCII letters,
// digits and dashes, starting with a letter and not ending with a dash.
// Accented Latin letters are transliterated; any other run of characters
// becomes one dash. A result that would start with a digit gets "project-" in
// front, and one with nothing left is "project". If maxLen is above zero the
// result is cut to it and any dash that leaves at the end is dropped.
func ResourceSlug(s string, maxLen int) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 0x300 && r <= 0x36f: // combining mark: belongs to the letter before it
			continue
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
		default:
			if t, ok := transliterations[r]; ok {
				if dash && b.Len() > 0 {
					b.WriteByte('-')
				}
				dash = false
				b.WriteString(t)
			} else {
				dash = true
			}
		}
	}
	name := b.String()
	switch {
	case name == "":
		name = "project"
	case name[0] >= '0' && name[0] <= '9':
		name = "project-" + name
	}
	if maxLen > 0 && len(name) > maxLen {
		name = strings.TrimRight(name[:maxLen], "-")
	}
	return name
}
