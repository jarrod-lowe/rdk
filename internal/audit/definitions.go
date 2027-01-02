package audit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/explain"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/policy"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/openapi"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/settings"
)

// Definition is one definition or policy.
type Definition struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	File string `json:"file"`
	// Policy and Version are of a shared policy: the source and the policy, and the source's version.
	Policy    string         `json:"policy,omitempty"`
	Version   string         `json:"version,omitempty"`
	AsWritten map[string]any `json:"as_written"`
	Settings  []Setting      `json:"settings"`
}

// Setting is one setting of a definition in one environment.
type Setting struct {
	Setting string `json:"setting"`
	// Environment is its name, or a type while there are no environments.
	Environment string `json:"environment"`
	Value       any    `json:"value"`
	// Default is rdk's own value, or null if it has none. Differs is whether Value is another. It is false where rdk has
	// none because somebody has to give one.
	Default any  `json:"rdk_default"`
	Differs bool `json:"differs"`
	// From is the file with the value, or null for rdk's own default.
	From *string `json:"from"`
	origin
	// InPlaceOf is what would hold without From, in order.
	InPlaceOf []Other `json:"in_place_of,omitempty"`
	// Unused is why the setting does nothing here.
	Unused string `json:"unused,omitempty"`
}

// Other is a value that does not hold, as something else comes before it.
type Other struct {
	Value any     `json:"value"`
	From  *string `json:"from"`
	origin
}

// origin is more about a file with a value.
type origin struct {
	// Policy and Version are of a shared policy, as in a Definition.
	Policy  string `json:"policy,omitempty"`
	Version string `json:"version,omitempty"`
	// Entry is what the value is listed under in the policy, such as size: large.
	Entry map[string]string `json:"entry,omitempty"`
	// ChosenIn is the file with the default that names the entry, if the definition does not name it.
	ChosenIn string `json:"chosen_in,omitempty"`
}

// definitions adds every definition and policy, with its settings.
func (b *builder) definitions() error {
	for _, d := range b.all() {
		written, err := b.read(d)
		if err != nil {
			return err
		}
		shared := settings.SharedOf(d)
		b.report.Definitions = append(b.report.Definitions, Definition{Name: d.Name, Kind: d.Kind, File: fileOf(d),
			Policy: shared.Policy, Version: shared.Version, AsWritten: written, Settings: b.settings(d)})
	}
	return nil
}

// read is a definition as it is written. It is without what an address has after a ?, as that can be a key.
func (b *builder) read(d parse.Definition) (map[string]any, error) {
	raw, err := b.store.ReadFile(fileOf(d))
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	if err := yaml.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("%s: %w", fileOf(d), err)
	}
	if fetches(d) {
		out, _ = withoutKeys(out).(map[string]any)
	}
	b.written[fileOf(d)] = out
	return out, nil
}

// withoutKeys cuts what is after a ? from every address.
func withoutKeys(v any) any {
	switch v := v.(type) {
	case string:
		if address := strings.ToLower(strings.TrimSpace(v)); strings.HasPrefix(address, "https:") { // rdk takes HTTPS:// too
			return schema.FetchedFile{Address: v}.Shown()
		}
	case map[string]any:
		out := map[string]any{}
		for k, inner := range v {
			out[k] = withoutKeys(inner)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, inner := range v {
			out[i] = withoutKeys(inner)
		}
		return out
	}
	return v
}

// fetches reports whether rdk gets files from an address in a definition.
func fetches(d parse.Definition) bool {
	k, _ := kind.Lookup(d.Kind)
	_, ok := k.(kind.Fetcher)
	return ok
}

// settings is every setting of a definition in every environment, whether or not anybody wrote it.
func (b *builder) settings(d parse.Definition) []Setting {
	out := []Setting{}
	k, _ := kind.Lookup(d.Kind)
	if policy.Is(d.Kind) {
		return append(out, b.walk(d, k.Schema().Fields, d.Attrs, nil, nil)...)
	}
	known := map[string]bool{}
	for _, r := range b.rows(d) {
		known[r.Name] = true
		for i, e := range b.envs {
			out = append(out, ofRow(r, r.Cells[i], e))
		}
	}
	return append(out, b.walk(d, k.Schema().Fields, d.Attrs, nil, known)...)
}

// rows is the settings that a policy can give a value, as rdk explain has them.
func (b *builder) rows(d parse.Definition) []explain.Row {
	if policy.Is(d.Kind) {
		return nil
	}
	return explain.Rows(apply.DefsDir, d, b.project.Settings, b.project.Files, b.envs)
}

// ofRow is one setting in one environment, from all that gives it a value there.
func ofRow(r explain.Row, cell []settings.Value, e naming.Environment) Setting {
	out := Setting{Setting: r.Name, Environment: e.Name, Value: cell[0].Value, Default: r.Setting.Default(e.Type), Unused: cell[0].Source.Unused}
	out.From, out.origin = from(cell[0].Source)
	if out.Unused != "" {
		return out
	}
	out.Differs = r.Setting.Name != "" && !same(out.Value, out.Default) // where alarms go is never for rdk to say
	for _, v := range cell[1:] {
		other := Other{Value: v.Value}
		other.From, other.origin = from(v.Source)
		out.InPlaceOf = append(out.InPlaceOf, other)
	}
	return out
}

// from is where a value was written.
func from(s settings.Source) (*string, origin) {
	if s.File == "" {
		return nil, origin{}
	}
	file := s.Path(apply.DefsDir)
	out := origin{Policy: s.Shared.Policy, Version: s.Shared.Version}
	if s.Entry != "" {
		out.Entry = map[string]string{s.Field: s.Entry}
		if s.Chosen != "" {
			out.ChosenIn = s.ChosenPath(apply.DefsDir)
		}
	}
	return &file, out
}

// walk is the fields that are not among known, by their paths: each setting of an object and of what a mapping has under
// a name by itself, and a list as a whole. The name and the description of the definition are not settings.
func (b *builder) walk(d parse.Definition, fields []schema.Field, attrs map[string]any, at []string, known map[string]bool) []Setting {
	var out []Setting
	for _, f := range fields {
		if at == nil && (f.Name == "name" || f.Name == "description") {
			continue
		}
		if _, has := attrs[f.Needs]; f.Needs != "" && !has {
			continue // it does nothing
		}
		p := append(slices.Clone(at), f.Name)
		if known[schema.SettingName(p...)] {
			continue
		}
		out = append(out, b.field(d, f, attrs[f.Name], p)...)
	}
	return out
}

func (b *builder) field(d parse.Definition, f schema.Field, v any, at []string) []Setting {
	inside, _ := v.(map[string]any)
	_, byType := v.(schema.ByType)
	governed, governs := schema.Field{}, false
	if policy.Is(d.Kind) {
		if v == nil {
			return nil // what a policy leaves out is with the definitions that it is about
		}
		governed, governs = settings.Governs(d.Kind, at)
	}
	switch {
	case governs:
		return b.governed(d, governed, inside, at)
	case f.Type == schema.ObjectType && inside != nil:
		return b.walk(d, f.Fields, inside, at, nil)
	case f.Type == schema.MapType && inside != nil && !byType:
		var out []Setting
		for _, key := range slices.Sorted(maps.Keys(inside)) {
			out = append(out, b.field(d, *f.Item, inside[key], append(slices.Clone(at), key))...)
		}
		return out
	}
	written, isWritten := lookup(b.written[fileOf(d)], at)
	var out []Setting
	for _, e := range b.envs {
		s := Setting{Setting: schema.SettingName(at...), Environment: e.Name, Default: plain(settings.Default(f, e.Type), nil, e.Type)}
		if s.Value = plain(v, written, e.Type); v == nil {
			s.Value = s.Default
		}
		if fetches(d) {
			s.Value = withoutKeys(s.Value)
		}
		if isWritten {
			file := fileOf(d)
			s.From = &file
			shared := settings.SharedOf(d)
			s.Policy, s.Version = shared.Policy, shared.Version
			s.Differs = !same(s.Value, s.Default) && !(f.Required && s.Default == nil)
		}
		out = append(out, s)
	}
	return out
}

// governed is what a policy says of one setting in each environment that it says something of.
func (b *builder) governed(d parse.Definition, f schema.Field, values map[string]any, at []string) []Setting {
	var out []Setting
	for _, e := range b.envs {
		v, ok := schema.ByType(values).In(e.Type)
		if !ok {
			continue
		}
		file, shared := fileOf(d), settings.SharedOf(d)
		s := Setting{Setting: schema.SettingName(at...), Environment: e.Name, Value: v, Default: settings.Default(f, e.Type), From: &file,
			origin: origin{Policy: shared.Policy, Version: shared.Version}}
		s.Differs = !same(s.Value, s.Default)
		out = append(out, s)
	}
	return out
}

// lookup is what a definition has at a path, as it is written.
func lookup(doc map[string]any, at []string) (any, bool) {
	v, ok := doc[at[0]]
	if !ok || len(at) == 1 {
		return v, ok
	}
	inside, _ := v.(map[string]any)
	return lookup(inside, at[1:])
}

// plain is a value as JSON can have it, in environments of one type. written is the same value as the author wrote
// it, for what rdk keeps in a form of its own.
func plain(v, written any, typ string) any {
	switch v := v.(type) {
	case nil, bool, string, []string, []any,
		int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64, json.Number:
		return v
	case schema.ByType:
		is, _ := v.In(typ)
		if by, ok := written.(map[string]any); ok {
			written, _ = schema.ByType(by).In(typ)
		}
		return plain(is, written, typ)
	case schema.TypeRef:
		if v.AWS != "" {
			return map[string]any{"aws": v.AWS}
		}
		if v.Schema != "" {
			return map[string]any{"schema": v.Schema}
		}
		return map[string]any{"type": v.Type}
	case map[string]any:
		out := map[string]any{}
		for key, inner := range v {
			was, _ := written.(map[string]any)
			out[key] = plain(inner, was[key], typ)
		}
		return out
	case []map[string]any:
		out := make([]any, len(v))
		was, _ := written.([]any)
		for i, inner := range v {
			var w any
			if i < len(was) {
				w = was[i]
			}
			out[i] = plain(inner, w, typ)
		}
		return out
	}
	if written == nil {
		return v // rather than lose it
	}
	return written // such as a list of perm.Statement
}

// same reports whether two values are equal, whatever sort of number each is.
func same(a, b any) bool { return reflect.DeepEqual(number(a), number(b)) }

func number(v any) any {
	type digits string
	switch r := reflect.ValueOf(v); {
	case r.CanInt():
		return digits(strconv.FormatInt(r.Int(), 10))
	case r.CanUint():
		return digits(strconv.FormatUint(r.Uint(), 10))
	}
	return v
}

// Document is a file that a definition names, and that rdk works with: an API's OpenAPI document, with each schema that has a
// file of its own and that it uses, or a step function's steps.
type Document struct {
	Definition string          `json:"definition"`
	File       string          `json:"file"`
	Content    json.RawMessage `json:"content"`
}

func (b *builder) documents() error {
	for _, d := range b.project.Definitions {
		var files []string
		k, _ := kind.Lookup(d.Kind)
		if r, ok := k.(kind.DocumentReader); ok {
			file, _ := r.DocumentPath(d.Attrs)
			files = append(append(files, file), schemaFiles(k, d.Attrs)...)
		}
		if f, ok := k.(kind.Fetcher); ok {
			for _, c := range f.Fetches(d.Attrs) {
				files = append(files, schema.FetchedPath(d.Name, c.Name))
			}
		}
		for _, file := range files {
			raw, err := b.store.ReadFile(file)
			if err != nil {
				return err
			}
			content, err := asJSON(raw, file)
			if err != nil {
				return fmt.Errorf("%s: %w", file, err)
			}
			b.report.Documents = append(b.report.Documents, Document{Definition: d.Name, File: file, Content: content})
		}
	}
	return nil
}

// schemaFiles are the files of the project's schemas that a definition's document uses.
func schemaFiles(k kind.Kind, attrs map[string]any) []string {
	if u, ok := k.(kind.SchemaUser); ok {
		return u.SchemaFiles(attrs)
	}
	return nil
}

// asJSON is a file in YAML or JSON as JSON.
func asJSON(raw []byte, file string) (json.RawMessage, error) {
	out, err := openapi.JSON(raw, file)
	if err == nil {
		return json.RawMessage(bytes.TrimSpace(out)), nil
	}
	var doc any // that reader takes no aliases
	if yaml.Unmarshal(raw, &doc) != nil {
		return nil, err
	}
	return json.Marshal(doc)
}
