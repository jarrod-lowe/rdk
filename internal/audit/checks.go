package audit

import (
	"errors"
	"io/fs"
	"regexp"
	"strings"
)

// The values of Check.Type.
const (
	accepted    = "accepted" // a finding that the project accepts
	ownSettings = "settings" // a settings file of the project's own, in place of rdk's
	comment     = "comment"  // a comment that switches off a rule
)

// Check is one thing that the project says to the checks of its code.
type Check struct {
	Type string `json:"type"`
	// Check is the tool, or the check of rdk's, that it is for.
	Check string `json:"check"`
	File  string `json:"file"`
	Line  int    `json:"line,omitempty"`

	// ID is the vulnerability or the rule that is accepted, Until the last day of that, and In the file with the finding,
	// at a line of it.
	ID    string `json:"id,omitempty"`
	Until string `json:"until,omitempty"`
	In    string `json:"in,omitempty"`
	At    int    `json:"at,omitempty"`

	// Used is false for a settings file that gives way to another one. Text is what it says, or null if it could have a
	// secret.
	Used *bool   `json:"used,omitempty"`
	Text *string `json:"text,omitempty"`

	// Form is what a comment begins with, such as nolint, and Rules the rules that it names. Without any, it is for all.
	Form  string   `json:"form,omitempty"`
	Rules []string `json:"rules,omitempty"`

	// Reason is null if none is written. Of the secret scanner's files it is always null.
	Reason *string `json:"reason"`
}

// secretScanner is the check for secrets. What its files say can have one in it, and a file of its accepted findings
// has a reason for each. So only the place and the rule of a finding are in the report, and never the text.
const secretScanner = "betterleaks"

// acceptFile is a file with findings that the project accepts. Each is in the root of the repository.
type acceptFile struct {
	file, check string
	// line has the groups id, and until, reason, in and at if there are any.
	line *regexp.Regexp
	// above says that the reason is in the comment before the line.
	above bool
}

var acceptFiles = []acceptFile{
	{file: ".govulncheck-accept", check: "govulncheck", line: regexp.MustCompile(`^(?P<id>\S+)\s+(?P<until>\S+)(?:\s+(?P<reason>.*))?$`)},
	{file: ".osv-accept", check: "osv-scanner", line: regexp.MustCompile(`^(?P<id>\S+)\s+(?P<until>\S+)(?:\s+(?P<reason>.*))?$`)},
	// trivy takes exp:<day> after an id.
	{file: ".trivyignore", check: "trivy", line: regexp.MustCompile(`^(?P<id>[^\s#]+)(?:\s+exp:(?P<until>[0-9-]+))?(?:\s+#\s*(?P<reason>.*))?`), above: true},
	// A fingerprint is [<commit>:]<file>:<rule>:<line>.
	{file: ".betterleaksignore", check: secretScanner, line: fingerprint},
	{file: ".gitleaksignore", check: secretScanner, line: fingerprint},
}

var fingerprint = regexp.MustCompile(`^(?:[0-9a-f]{7,64}:)?(?P<in>\S+):(?P<id>[a-z0-9]+(?:-[a-z0-9]+)*):(?P<at>[0-9]+)$`)

// ownFiles are the settings files that take the place of rdk's for a check. Of each list, the checks use the first
// that is there, and nothing if more is than one. A test compares them with the scripts of the checks (own_config).
var ownFiles = []struct {
	check string
	files []string
}{
	{secretScanner, []string{".betterleaks.toml", ".gitleaks.toml"}},
	{"golangci-lint", []string{".golangci.yml", ".golangci.yaml", ".golangci.toml", ".golangci.json"}},
	{"rumdl", []string{".rumdl.toml", "rumdl.toml", ".markdownlint.json", ".markdownlint.jsonc", ".markdownlint.yaml", ".markdownlint.yml"}},
	{"vacuum", []string{".vacuum.yaml", ".vacuum.yml", ".spectral.yaml", ".spectral.yml"}},
	{"shellcheck", []string{".shellcheckrc", "shellcheckrc"}},
	{"shfmt", []string{".editorconfig"}},
	{"tflint", []string{".tflint.hcl"}},
	{"trivy", []string{"trivy.yaml"}},
	{"actionlint", []string{".github/actionlint.yaml", ".github/actionlint.yml"}},
	{"zizmor", []string{".github/zizmor.yml", ".github/zizmor.yaml", "zizmor.yml", "zizmor.yaml"}},
}

// checks finds what the project accepts, its own settings files, and the comments that switch off a rule.
func (b *builder) checks() error {
	for _, f := range acceptFiles {
		raw, there, err := b.readIf(f.file)
		if err != nil {
			return err
		}
		if there {
			b.report.Checks = append(b.report.Checks, f.read(raw)...)
		}
	}
	for _, own := range ownFiles {
		used := true
		for _, file := range own.files {
			raw, there, err := b.readIf(file)
			if err != nil {
				return err
			}
			if !there {
				continue
			}
			c := Check{Type: ownSettings, Check: own.check, File: file, Used: new(bool)}
			*c.Used, used = used, false
			if own.check != secretScanner {
				text := string(raw)
				c.Text = &text
			}
			b.report.Checks = append(b.report.Checks, c)
		}
	}
	return b.comments()
}

// readIf is a file, and whether there is one.
func (b *builder) readIf(file string) ([]byte, bool, error) {
	raw, err := b.store.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	return raw, err == nil, err
}

func (f acceptFile) read(raw []byte) []Check {
	var out []Check
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		c := Check{Type: accepted, Check: f.check, File: f.file, Line: i + 1}
		if m := f.line.FindStringSubmatch(line); m != nil {
			group := func(name string) string {
				if n := f.line.SubexpIndex(name); n >= 0 {
					return strings.TrimSpace(m[n])
				}
				return ""
			}
			c.ID, c.Until, c.In, c.Reason = group("id"), group("until"), group("in"), reason(group("reason"))
			c.At = toInt(group("at"))
		}
		if f.above && c.Reason == nil {
			c.Reason = reason(above(lines, i, "#"))
		}
		out = append(out, c)
	}
	return out
}
