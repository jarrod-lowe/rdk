package generate

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/connect"
)

// connectionsSection is the README's "Connections" section for the graph, or
// the empty string when there are no connections. It reads the graph only, so
// it answers "what shapes this resource's IAM?" from the same data that drives
// the generated Terraform. Items are sub-bullets rather than long lines so the
// output stays readable and passes markdownlint.
func connectionsSection(g connect.Graph) string {
	nodes := g.Nodes()
	if len(nodes) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n## Connections\n")
	for _, n := range nodes {
		b.WriteString(fmt.Sprintf("\n### %s (%s)\n", n.Name, n.Kind))
		if len(n.Out) > 0 {
			b.WriteString("\nConnects to:\n\n")
			for _, l := range n.Out {
				b.WriteString(fmt.Sprintf("- %s (%s)\n", l.Target, l.TargetKind))
				writeSettings(&b, l.Settings)
				var keys []string
				for _, r := range l.Rendered {
					if p, ok := r.Pair(); ok {
						keys = append(keys, codeSpan(p.Key))
					}
				}
				sort.Strings(keys)
				if len(keys) > 0 {
					b.WriteString(fmt.Sprintf("  - Receives: %s\n", strings.Join(keys, ", ")))
				}
			}
		}
		if len(n.In) > 0 {
			b.WriteString("\nConnected from:\n\n")
			for _, in := range n.In {
				b.WriteString(fmt.Sprintf("- %s (%s)\n", in.Consumer, in.ConsumerKind))
				writeSettings(&b, in.Settings)
			}
		}
	}
	return b.String()
}

// writeSettings writes the settings as `key: value` code spans, sorted by key.
func writeSettings(b *strings.Builder, settings map[string]any) {
	keys := make([]string, 0, len(settings))
	for k := range settings {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	items := make([]string, 0, len(keys))
	for _, k := range keys {
		items = append(items, codeSpan(k+": "+settingText(settings[k])))
	}
	if len(items) > 0 {
		b.WriteString(fmt.Sprintf("  - Settings: %s\n", strings.Join(items, ", ")))
	}
}

// settingText renders a setting value deterministically.
func settingText(v any) string {
	switch v := v.(type) {
	case string:
		return escapeNewlines(v)
	case bool, int, int64, float64:
		return fmt.Sprint(v)
	}
	j, err := json.Marshal(v) // sorted map keys, so deterministic
	if err != nil {
		return fmt.Sprintf("%T", v)
	}
	return string(j)
}

// escapeNewlines makes line breaks visible, so a setting can never break the
// list item (or the code span) it is written in.
func escapeNewlines(s string) string {
	return strings.NewReplacer("\r", `\r`, "\n", `\n`).Replace(s)
}

// codeSpan renders s as an inline Markdown code span. The fence is one
// backtick longer than the longest run inside s, and s is padded with a space
// when it starts or ends with a backtick, so any text is shown literally.
func codeSpan(s string) string {
	longest, run := 0, 0
	for _, r := range s {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", longest+1)
	if strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") {
		s = " " + s + " "
	}
	return fence + s + fence
}
