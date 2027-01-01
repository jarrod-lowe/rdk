package audit

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/settings"
)

// Text is the bypasses for people, in groups, and what rdk cannot see.
func (r Report) Text() string {
	var b strings.Builder
	switch n := len(r.Bypasses); n {
	case 0:
		b.WriteString("Nothing that rdk can see is less safe than its own defaults.\n")
	case 1:
		b.WriteString("1 thing is less safe than rdk's own default.\n")
	default:
		b.WriteString(strconv.Itoa(n) + " things are less safe than rdk's own defaults.\n")
	}
	last := -1
	for _, x := range r.Bypasses {
		if g := groupOf(x.Type); g != last {
			last = g
			title := "Other"
			if g < len(groups) {
				title = groups[g].title
			}
			b.WriteString("\n" + title + "\n")
		}
		b.WriteString("  " + x.says() + "\n    " + x.where() + "\n    " + x.why() + "\n")
	}
	if len(r.NotSeen) > 0 {
		b.WriteString("\nWhat rdk can't see\n")
		for _, s := range r.NotSeen {
			b.WriteString("  " + oneLine(s) + "\n")
		}
	}
	return strings.TrimSuffix(b.String(), "\n")
}

func (x Bypass) says() string {
	var out string
	switch {
	case x.Type == rolloutSkipped:
		out = "this run gives new code every call at once, whatever the policy and the alarms say. Started by " + x.StartedBy
	case x.Type == noReviewers:
		out = "nobody has to approve a deployment"
	case x.Setting != "" && x.Value != nil && x.About == "":
		out = x.Setting + " is " + text(x.Value)
		if x.Default != nil {
			out += ", and rdk's default is " + text(x.Default)
		}
	case x.Value != nil:
		out = x.About + ": " + text(x.Value)
	default:
		out = x.About
	}
	if x.Resource != "" {
		out = x.Resource + ": " + out
	}
	if len(x.Environments) > 0 {
		out += ", in " + settings.And(x.Environments)
	}
	if x.Until != "" {
		out += ", until " + x.Until
	}
	return oneLine(out)
}

func (x Bypass) where() string {
	if x.Line > 0 {
		return fmt.Sprintf("%s:%d", x.File, x.Line)
	}
	if x.File == "" {
		return oneLine(x.Run)
	}
	return x.File
}

func (x Bypass) why() string {
	switch {
	case x.Reason != nil:
		return "reason: " + oneLine(*x.Reason)
	case x.Type == acceptedSecret:
		return "rdk doesn't show if there is a reason, as the text in this file could have a secret"
	}
	return "no reason given"
}

// oneLine is a text of an author's without what would break the list, or a terminal.
func oneLine(s string) string {
	return strings.Map(func(r rune) rune {
		if r < ' ' || r >= 0x7f && r < 0xa0 {
			return -1
		}
		return r
	}, strings.Join(strings.Fields(s), " "))
}
