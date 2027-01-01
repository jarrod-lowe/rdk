package audit

import (
	"bytes"
	"cmp"
	"fmt"
	"go/scanner"
	"go/token"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/pipeline"
)

const workflows = ".github/workflows/"

// ownWorkflow reports whether rdk makes a workflow.
func ownWorkflow(file string) bool {
	return file == pipeline.WorkflowPath || file == pipeline.SecurityWorkflowPath
}

// form is one sort of comment that switches off a rule.
type form struct {
	name, check string
	in          func(file string, raw []byte) bool
	// comment finds it, with the groups rules and reason, which can both be left out.
	comment *regexp.Regexp
	// above is what a comment begins with, if the reason is in the one on the line before. It is empty for a form that
	// has a place of its own for a reason.
	above string
}

func ending(ends ...string) func(string, []byte) bool {
	return func(file string, _ []byte) bool { return slices.Contains(ends, path.Ext(file)) }
}

func shell(file string, raw []byte) bool {
	first, _, _ := bytes.Cut(raw, []byte("\n"))
	return ending(".sh", ".bash")(file, raw) || shebang.Match(first) || github(file, raw) // in the scripts of a workflow
}

var shebang = regexp.MustCompile(`^#!.*\b(ba|da|k)?sh\b`)

func github(file string, _ []byte) bool {
	return strings.HasPrefix(file, ".github/") && slices.Contains([]string{".yml", ".yaml"}, path.Ext(file))
}

var (
	goCode     = ending(".go")
	typescript = ending(".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs")
	terraform  = ending(".tf", ".hcl", ".tfvars")
	markdown   = ending(".md", ".markdown")
)

// forms are all that rdk looks for. Those in Go are looked for in comments only, as rdk can read Go. The report names
// them, so a receiver can see what was looked for.
var forms = []form{
	{name: "nolint", check: "golangci-lint", in: goCode, comment: regexp.MustCompile(`^//\s*nolint\b(?::(?P<rules>[\w, -]+))?(?:\s*//\s*(?P<reason>.*))?`)},
	{name: "#nosec", check: "gosec", in: goCode, comment: regexp.MustCompile(`#nosec\b(?P<rules>(?:\s+G\d+)*)(?:\s*--\s*(?P<reason>.*))?`)},
	{name: "lint:ignore", check: "staticcheck", in: goCode, comment: regexp.MustCompile(`^//\s*lint:(?:file-)?ignore\s+(?P<rules>\S+)(?:\s+(?P<reason>.*))?`)},
	{name: "revive:disable", check: "revive", in: goCode, comment: regexp.MustCompile(`^//\s*revive:disable[\w-]*(?::(?P<rules>\S+))?(?:\s+(?P<reason>.*))?`)},
	{name: "shellcheck disable", check: "shellcheck", in: shell, comment: regexp.MustCompile(`^\s*#\s*shellcheck\s+(?:\S+=\S+\s+)*disable=(?P<rules>[\w,-]+)(?:[^#]*#\s*(?P<reason>.*))?`)},
	{name: "zizmor: ignore", check: "zizmor", in: github, comment: regexp.MustCompile(`#\s*zizmor:\s*ignore\[(?P<rules>[^\]]*)\]\s*(?P<reason>.*)`)},
	{name: "oxlint-disable", check: "oxlint", in: typescript, comment: regexp.MustCompile(`(?://|/\*|\*)\s*(?:oxlint|eslint)-disable(?:-next-line|-line)?\b(?P<rules>.*?)(?:\s--+\s+(?P<reason>.*?))?(?:\*/.*)?$`)},
	{name: "@ts-expect-error", check: "typescript", in: typescript, comment: regexp.MustCompile(`(?://|/\*|\*)\s*@ts-(?:ignore|expect-error|nocheck)\b[\s:-]*(?P<reason>.*?)(?:\*/.*)?$`)},
	{name: "tflint-ignore", check: "tflint", in: terraform, comment: regexp.MustCompile(`(?:#|//)\s*tflint-ignore(?:-file)?:\s*(?P<rules>[^#]*)(?:#\s*(?P<reason>.*))?`), above: "#"},
	{name: "trivy:ignore", check: "trivy", in: terraform, comment: regexp.MustCompile(`(?:#|//)\s*(?:trivy|tfsec):ignore:(?P<rules>\S+)(?:\s+(?P<reason>.*))?`), above: "#"},
	{name: "rumdl-disable", check: "rumdl", in: markdown, comment: regexp.MustCompile(`<!--\s*(?:rumdl|markdownlint)-disable(?:-next-line|-line|-file)?\b(?P<rules>.*?)-->`), above: "<!--"},
	{name: "x-lint-ignore", check: "vacuum", comment: regexp.MustCompile(`^\s*(?:-\s+)?["']?x-lint-ignore["']?\s*:\s*(?P<rules>[^#]*)(?:#\s*(?P<reason>.*))?`), above: "#"},
}

// allowed is how a line says to the secret scanner that what is on it is no secret. Nothing of the line is in the report.
var allowed = regexp.MustCompile(`(?:betterleaks|gitleaks):allow`)

// comments looks for the forms in the files that the checks look at: none in rdk-managed/, which rdk makes, and only the
// secret scanner's in testdata and vendor directories.
func (b *builder) comments() error {
	documents := map[string]bool{} // vacuum looks at those of this project's own APIs
	for _, d := range b.project.Definitions {
		k, _ := kind.Lookup(d.Kind)
		if r, ok := k.(kind.DocumentReader); ok {
			file, _ := r.DocumentPath(d.Attrs)
			documents[path.Clean(file)] = true
			for _, more := range schemaFiles(k, d.Attrs) {
				documents[more] = true
			}
		}
	}
	for _, file := range b.files {
		if strings.HasPrefix(file, apply.ManagedDir+"/") || slices.ContainsFunc(acceptFiles, func(f acceptFile) bool { return f.file == file }) {
			continue
		}
		raw, err := b.store.ReadFile(file)
		if err != nil {
			return err
		}
		if bytes.IndexByte(raw[:min(len(raw), 8000)], 0) >= 0 {
			continue // it is no text
		}
		lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
		others := strings.Contains("/"+file, "/testdata/") || strings.Contains("/"+file, "/vendor/")
		var found []Check
		for _, f := range forms {
			if others || f.in == nil && !documents[file] || f.in != nil && !f.in(file, raw) || ownWorkflow(file) {
				continue
			}
			if f.in == nil {
				entries, err := f.inDocument(file, raw, lines)
				if err != nil {
					return err
				}
				found = append(found, entries...)
				continue
			}
			for _, c := range f.candidates(file, raw, lines) {
				if one, ok := f.read(c.text, c.line-1, lines); ok {
					one.File = file
					found = append(found, one)
				}
			}
		}
		for i, line := range lines {
			if allowed.MatchString(line) {
				found = append(found, Check{Type: comment, Check: secretScanner, File: file, Line: i + 1, Form: "betterleaks:allow"})
			}
		}
		slices.SortStableFunc(found, func(a, b Check) int { return cmp.Compare(a.Line, b.Line) })
		b.report.Checks = append(b.report.Checks, found...)
	}
	return nil
}

// candidate is a line that can have a comment, or only the comment of it.
type candidate struct {
	line int
	text string
}

func (f form) candidates(file string, raw []byte, lines []string) []candidate {
	var out []candidate
	switch {
	case goCode(file, raw):
		set := token.NewFileSet()
		var s scanner.Scanner
		s.Init(set.AddFile(file, -1, len(raw)), raw, func(token.Position, string) {}, scanner.ScanComments)
		for {
			pos, tok, text := s.Scan()
			if tok == token.EOF {
				return out
			}
			if tok == token.COMMENT {
				first := set.PositionFor(pos, false).Line
				for i, line := range strings.Split(text, "\n") {
					out = append(out, candidate{first + i, line})
				}
			}
		}
	case markdown(file, raw):
		fence := ""
		for i, line := range lines {
			start := strings.TrimSpace(line)
			switch {
			case fence == "" && (strings.HasPrefix(start, "```") || strings.HasPrefix(start, "~~~")):
				fence = start[:3]
			case fence != "":
				if strings.HasPrefix(start, fence) {
					fence = ""
				}
			default:
				out = append(out, candidate{i + 1, inCode.ReplaceAllString(line, "")})
			}
		}
		return out
	}
	for i, line := range lines {
		out = append(out, candidate{i + 1, line})
	}
	return out
}

var inCode = regexp.MustCompile("`[^`]*`")

// read is what a candidate switches off, if it does. i is its line, from 0.
func (f form) read(text string, i int, lines []string) (Check, bool) {
	m := f.comment.FindStringSubmatch(text)
	if m == nil {
		return Check{}, false
	}
	c := Check{Type: comment, Check: f.check, Line: i + 1, Form: f.name}
	if n := f.comment.SubexpIndex("rules"); n >= 0 {
		c.Rules = rulesIn(m[n])
	}
	if n := f.comment.SubexpIndex("reason"); n >= 0 {
		c.Reason = reason(strings.TrimSpace(m[n]))
	}
	if c.Reason == nil && f.above != "" {
		c.Reason = reason(above(lines, i, f.above))
	}
	return c, true
}

// inDocument finds the form as a key anywhere in a YAML or JSON document, also in a mapping on one line.
func (f form) inDocument(file string, raw []byte, lines []string) ([]Check, error) {
	doc, err := parser.ParseBytes(raw, 0)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	var out []Check
	for _, d := range doc.Docs {
		for _, n := range ast.Filter(ast.MappingValueType, d.Body) {
			entry, ok := n.(*ast.MappingValueNode)
			if !ok || entry.Key.GetToken().Value != f.name {
				continue
			}
			c := Check{Type: comment, Check: f.check, File: file, Line: entry.Key.GetToken().Position.Line, Form: f.name}
			values := []ast.Node{entry.Value}
			if list, ok := entry.Value.(*ast.SequenceNode); ok {
				values = list.Values
			}
			for _, v := range values {
				c.Rules = append(c.Rules, rulesIn(v.GetToken().Value)...)
			}
			i := c.Line - 1
			if _, why, ok := strings.Cut(lines[i], " #"); ok {
				c.Reason = reason(strings.TrimSpace(why))
			}
			if c.Reason == nil {
				c.Reason = reason(above(lines, i, f.above))
			}
			// It can also be above the key that the line is directly under.
			if c.Reason == nil && i > 0 && indent(lines[i-1]) < indent(lines[i]) && strings.HasSuffix(strings.TrimSpace(lines[i-1]), ":") {
				c.Reason = reason(above(lines, i-1, f.above))
			}
			out = append(out, c)
		}
	}
	return out, nil
}

func indent(line string) int { return len(line) - len(strings.TrimLeft(line, " ")) }

func rulesIn(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune(", \t[]\"'", r) })
}

// above is the comment that ends on the line before i, without its marks. A comment that switches something off is not a
// reason, so the lines above that one are looked at.
func above(lines []string, i int, mark string) string {
	var out []string
	for i--; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		text, ok := strings.CutPrefix(line, mark)
		if !ok && mark == "#" {
			text, ok = strings.CutPrefix(line, "//")
		}
		if !ok {
			break
		}
		if slices.ContainsFunc(forms, func(f form) bool { return f.comment.MatchString(line) }) {
			if len(out) > 0 {
				break
			}
			continue
		}
		out = append(out, strings.TrimSpace(strings.TrimSuffix(strings.TrimLeft(text, "#"), "-->")))
	}
	slices.Reverse(out)
	return strings.TrimSpace(strings.Join(out, " "))
}

func toInt(s string) int {
	n, _ := strconv.Atoi(s) // it has only digits, or there is none
	return n
}
