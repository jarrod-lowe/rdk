package classification

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/encryptionkey"
	"github.com/jarrod-lowe/rdk/internal/kind/policy"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/settings"
)

// keysOf is the project's encryption keys, by name.
func keysOf(defs []parse.Definition) map[string]parse.Definition {
	out := map[string]parse.Definition{}
	for _, d := range defs {
		if d.Kind == encryptionkey.Name {
			out[d.Name] = d
		}
	}
	return out
}

func allows(key parse.Definition, class string) bool {
	allowed := encryptionkey.Allowed(key.Attrs)
	return len(allowed) == 0 || slices.Contains(allowed, class)
}

// Keys checks what each encryption key may be used for (DD-84): that the classifications in its list exist and fit in its
// tag, and that whatever refers to it has one of them. All it returns is mistakes, which have no level and no exception:
// to use the key for more, add that to its list. AWS checks none of this.
func (t Table) Keys(defs []parse.Definition) []diag.Diagnostic {
	var ds []diag.Diagnostic
	keys := keysOf(defs)
	for _, d := range defs {
		if key, is := keys[d.Name]; is && d.Kind == encryptionkey.Name {
			ds = append(ds, t.keysList(key)...)
		}
		k, _ := kind.Lookup(d.Kind)
		r, ok := k.(kind.Referrer)
		if !ok {
			continue
		}
		for _, ref := range r.References(d.Attrs) {
			key, is := keys[ref.Resource]
			class, _ := d.Attrs[schema.DataClassification].(string)
			if !is || allows(key, class) {
				continue
			}
			allowed := settings.And(encryptionkey.Allowed(key.Attrs))
			what := "has no " + schema.DataClassification
			hint := fmt.Sprintf("give %q one of those classifications if its data is that, or use another key", d.Name)
			if class != "" {
				what = "is " + class
				hint = fmt.Sprintf("use another key, or add %s to %s of %q, if the key may be used for that", class, encryptionkey.AllowedField, key.Name)
			}
			ds = append(ds, diag.Diagnostic{Code: diag.CodeKeyNotAllowed, File: d.File, Field: ref.Field,
				Summary: fmt.Sprintf("%q (kind %q) %s, and the key %q may be used only for %s (%s)", d.Name, d.Kind, what, key.Name, allowed, key.File),
				Hint:    hint})
		}
	}
	return ds
}

func (t Table) keysList(key parse.Definition) []diag.Diagnostic {
	var ds []diag.Diagnostic
	given, _ := key.Attrs[encryptionkey.AllowedField].([]string)
	for i, class := range given {
		if _, known := t.classes[class]; !known {
			ds = append(ds, t.unknown(key.File, schema.Place{Field: fmt.Sprintf("%s[%d]", encryptionkey.AllowedField, i)}, class))
		}
	}
	if n := utf8.RuneCountInString(encryptionkey.Classification(key.Attrs, "")); n > encryptionkey.MaxTag {
		ds = append(ds, diag.Diagnostic{Code: diag.CodeKeyClassificationsTooLong, File: key.File, Field: encryptionkey.AllowedField,
			Summary: fmt.Sprintf("the names in %q come to %d characters with a + between them, and AWS takes %d in the key's tag", encryptionkey.AllowedField, n, encryptionkey.MaxTag),
			Hint:    "make a key for some of them and another for the rest, or give the classifications shorter names"})
	}
	return ds
}

// encryption finds data whose classification asks for a key of the project's own, and that has one of AWS's. It is the
// same in each environment. Logs and Terraform's state are no finding, as they cannot have such a key: the README says so.
func (h *handler) encryption(c Class, keys map[string]parse.Definition) {
	if c.Encryption != policy.EncryptionOwnKey || len(h.does) == 0 {
		return
	}
	d := diag.Diagnostic{Code: diag.CodeEncryptionTooWeak,
		Summary: fmt.Sprintf("%s, which needs %s: %s (%s), and it has a key of AWS's", h.is(c), policy.EncryptionField, c.Encryption, c.File)}
	switch h.does[0].AtRest {
	case schema.AtRestAWSKey:
		d.Field = schema.EncryptionKey
		var names []string
		for name, key := range keys {
			if allows(key, c.Name) {
				names = append(names, name)
			}
		}
		slices.Sort(names)
		d.Hint = fmt.Sprintf("name one of the project's keys with %s. There is none for %s yet: define one with kind: %s. ", schema.EncryptionKey, c.Name, encryptionkey.Name)
		if len(names) > 0 {
			d.Hint = fmt.Sprintf("name one of the project's keys with %s: %s. ", schema.EncryptionKey, strings.Join(names, ", "))
		}
	case schema.AtRestOnlyAWSKey:
		d.Summary += fmt.Sprintf(". rdk cannot give a %s a key of the project's own yet", h.r.Kind)
		d.Hint = "keep this data out of it for now. "
	default:
		return
	}
	d.Hint += h.anException(policy.EncryptionTooWeak, "")
	h.triggered[policy.EncryptionTooWeak] = true
	h.report(h.levelOf(policy.EncryptionTooWeak, h.r.Name, h.r.Kind), d)
}
