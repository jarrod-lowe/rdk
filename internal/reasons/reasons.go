// Package reasons checks the reasons that authors give, in a definition, for what rdk would
// otherwise refuse. Someone reads each later, so it has to say something and hide nothing.
package reasons

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The lengths of a reason. The longest keeps the template of the deploy roles under
// CloudFormation's limit; the shortest refuses "x".
const Min, Max = 10, 200

// Problem is one thing that is wrong with a reason.
type Problem struct {
	Text string // goes after the name of the field
	Hint string // empty if there is nothing to say but to write a better one
}

// Check is what is wrong with a reason. Hidden characters are for Hidden to find.
func Check(text string) []Problem {
	var out []Problem
	t := strings.TrimSpace(text)
	if utf8.RuneCountInString(t) < Min || utf8.RuneCountInString(text) > Max {
		out = append(out, Problem{Text: fmt.Sprintf("must be a reason of %d to %d characters", Min, Max)})
	}
	if len(t) > 1 && t[0] == '<' && strings.IndexAny(t[1:], "<>") == len(t)-2 && t[len(t)-1] == '>' {
		out = append(out, Problem{fmt.Sprintf("is %q, which is a place to fill in and not a reason", t), "write the reason in place of <...>"})
	}
	return out
}

// Hidden reports whether a text that people are shown has something that they could not see, or that
// would change how the rest looks, such as a line break or a bidirectional character.
func Hidden(s string) bool {
	return !utf8.ValidString(s) || strings.ContainsFunc(s, func(r rune) bool {
		return !unicode.IsPrint(r) || r == 0x2800 ||
			unicode.In(r, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point, unicode.Bidi_Control)
	})
}
