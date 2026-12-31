package deployment

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"sort"
	"strings"

	"github.com/goccy/go-yaml"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// Load reads every deployment file under dir (DefaultDir, through the store),
// in path order, and validates each against the schema. The first problem is
// returned as a diagnostic naming the file. A file nobody chose to put there
// (.DS_Store, a vim swap file, an editor's leftover) is not a deployment and
// not an error: it comes back as the same warning rdk/ gives, in path order. A directory that does not exist,
// or holds no files, gives no deployments: whether one is needed is for the
// caller. Two paths that differ only in case are deployment-path-case, because
// a case-insensitive file system cannot hold both and only one can match
// GitHub's capitalisation. Nothing is checked against the definitions: see
// Check.
func Load(store repofs.Store, dir string) ([]File, []diag.Diagnostic, error) {
	all, err := listFiles(store, dir, "")
	if err != nil {
		return nil, nil, err
	}
	sort.Strings(all)
	var rels []string
	var warnings []diag.Diagnostic
	for _, rel := range all {
		if w, ok := parse.Ignorable(path.Base(rel)); ok {
			w.File = path.Join(dir, rel)
			warnings = append(warnings, w)
			continue
		}
		rels = append(rels, rel)
	}
	var out []File
	folded := map[string]string{} // lowercased path -> the first path with it
	for _, rel := range rels {
		full := path.Join(dir, rel)
		if first, dup := folded[strings.ToLower(rel)]; dup {
			return nil, nil, diag.New(diag.Diagnostic{
				Code:    diag.CodeDeploymentPathCase,
				File:    full,
				Summary: fmt.Sprintf("this path differs only in capitalisation from %s", path.Join(dir, first)),
				Hint:    "delete the one whose capitalisation GitHub does not use; a case-insensitive file system cannot hold both",
			})
		}
		folded[strings.ToLower(rel)] = rel
		p, err := ParsePath(rel)
		if err != nil {
			return nil, nil, atFile(err, full)
		}
		f, err := loadFile(store, full, p)
		if err != nil {
			return nil, nil, err
		}
		out = append(out, f)
	}
	return out, warnings, nil
}

// atFile makes a diagnostic's file the repository-relative path.
func atFile(err error, full string) error {
	var d *diag.Error
	if errors.As(err, &d) {
		d.File = full
	}
	return err
}

// listFiles returns the paths of every file under dir/sub, relative to dir.
func listFiles(store repofs.Store, dir, sub string) ([]string, error) {
	entries, err := store.ReadDir(path.Join(dir, sub))
	if err != nil {
		if sub == "" && errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, diag.Wrap(err, diag.Diagnostic{
			Code:    diag.CodeReadDefsDir,
			File:    path.Join(dir, sub),
			Summary: "cannot read the deployments directory",
			Hint:    "check it is a readable directory",
		})
	}
	var out []string
	for _, e := range entries {
		rel := path.Join(sub, e.Name)
		if !e.IsDir {
			out = append(out, rel)
			continue
		}
		more, err := listFiles(store, dir, rel)
		if err != nil {
			return nil, err
		}
		out = append(out, more...)
	}
	return out, nil
}

func loadFile(store repofs.Store, full string, p Path) (File, error) {
	raw, err := store.ReadFile(full)
	if err != nil {
		return File{}, diag.Wrap(err, diag.Diagnostic{
			Code:    diag.CodeReadFile,
			File:    full,
			Summary: "cannot read this deployment file",
		})
	}
	// One document per file, as for definitions: a second would be dropped
	// silently by a plain Unmarshal.
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil && !errors.Is(err, io.EOF) {
		return File{}, diag.Wrap(err, diag.Diagnostic{
			Code:    diag.CodeInvalidYAML,
			File:    full,
			Summary: "invalid YAML",
		})
	}
	var next map[string]any
	if err := dec.Decode(&next); !errors.Is(err, io.EOF) {
		return File{}, diag.New(diag.Diagnostic{
			Code:    diag.CodeMultiDocument,
			File:    full,
			Summary: "contains more than one YAML document (separated by '---')",
			Hint:    "a deployment file is one document",
		})
	}
	if len(doc) == 0 {
		return File{}, diag.New(diag.Diagnostic{
			Code:    diag.CodeEmptyFile,
			File:    full,
			Summary: "file is empty",
			Hint:    "a deployment file lists its github ids, aws accounts and environments",
		})
	}
	attrs, err := parse.ValidateDocument(full, "a deployment file", Schema().Fields, doc)
	if err != nil {
		return File{}, err
	}
	return fromAttrs(full, p, attrs), nil
}

// fromAttrs builds a File from attrs the schema has validated, so every value
// has the type the schema gives it.
func fromAttrs(full string, p Path, attrs map[string]any) File {
	str := func(m map[string]any, k string) string { v, _ := m[k].(string); return v }
	gh, _ := attrs["github"].(map[string]any)
	aws, _ := attrs["aws"].(map[string]any)
	f := File{
		Path:         p,
		File:         full,
		RepositoryID: str(gh, "repository_id"),
		OwnerID:      str(gh, "owner_id"),
		StatePrefix:  str(aws, "state_prefix"),
		StateProfile: str(aws, "state_profile"),
		Accounts:     map[string]string{},
		Environments: map[string]Environment{},
	}
	accounts, _ := aws["accounts"].(map[string]any)
	for name, v := range accounts {
		f.Accounts[name], _ = v.(string)
	}
	envs, _ := attrs["environments"].(map[string]any)
	for name, v := range envs {
		e, _ := v.(map[string]any)
		reviewers, _ := e["reviewers"].([]string)
		if reviewers == nil {
			reviewers = []string{}
		}
		f.Environments[name] = Environment{Region: str(e, "region"), Reviewers: reviewers, AlarmTopic: str(e, "alarm_topic"), DNSZones: zonesFrom(e)}
	}
	return f
}

func zonesFrom(environment map[string]any) map[string]DNSZone {
	out := map[string]DNSZone{}
	zones, _ := environment["dns_zones"].(map[string]any)
	for name, v := range zones {
		z, _ := v.(map[string]any)
		str := func(k string) string { v, _ := z[k].(string); return v }
		names, _ := z["names"].(map[string]any)
		given := map[string]string{}
		for asked, full := range names {
			given[asked], _ = full.(string)
		}
		out[name] = DNSZone{Type: str("type"), Domain: str("domain"), ZoneID: str("zone_id"), ReadRole: str("read_role"), WriteRole: str("write_role"), Names: given}
	}
	return out
}
