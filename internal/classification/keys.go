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
	"github.com/jarrod-lowe/rdk/internal/offer"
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
		check := func(ref offer.Reference, line int, about [2]string, class string) {
			key, is := keys[ref.Resource]
			if !is || allows(key, class) {
				return
			}
			what := fmt.Sprintf("%q (kind %q) has no %s", d.Name, d.Kind, schema.DataClassification)
			hint := fmt.Sprintf("give %q one of those classifications if its data is that, or use another key", d.Name)
			if class != "" {
				what = fmt.Sprintf("%s%q (kind %q)%s%s", about[0], d.Name, d.Kind, about[1], class)
				hint = fmt.Sprintf("use another key, or add %s to %s of %q, if the key may be used for that", class, encryptionkey.AllowedField, key.Name)
			}
			ds = append(ds, diag.Diagnostic{Code: diag.CodeKeyNotAllowed, File: d.File, At: line, Field: ref.Field,
				Summary: fmt.Sprintf("%s, and the key %q may be used only for %s (%s)", what, key.Name, settings.And(encryptionkey.Allowed(key.Attrs)), key.File),
				Hint:    hint})
		}
		class, _ := d.Attrs[schema.DataClassification].(string)
		k, _ := kind.Lookup(d.Kind)
		if r, ok := k.(kind.Referrer); ok {
			for _, ref := range r.References(d.Attrs) {
				check(ref, 0, [2]string{"", " is "}, class)
			}
		}
		if ref, ok := d.Logs.KeyReference(); ok {
			if d.Logs.Stated != nil {
				class = d.Logs.Stated.Class
			}
			check(ref, d.Logs.Place.Line, aboutLogs, class)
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

// nameAKey is the hint to name one of the keys that may be used for a classification. where is what goes after the field.
func nameAKey(c Class, keys map[string]parse.Definition, where string) string {
	var names []string
	for name, key := range keys {
		if allows(key, c.Name) {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return fmt.Sprintf("name one of the project's keys with %s%s. There is none for %s yet: define one with kind: %s. ", schema.EncryptionKey, where, c.Name, encryptionkey.Name)
	}
	slices.Sort(names)
	return fmt.Sprintf("name one of the project's keys with %s%s: %s. ", schema.EncryptionKey, where, strings.Join(names, ", "))
}

// recordsEncryption is what encryption is, for the definition's log and its traces (DD-90). Traces
// always have a key of AWS's, as X-Ray takes another only for a whole account and Region, which projects can share.
func (h *handler) recordsEncryption(c Class, keys map[string]parse.Definition) {
	if c.Encryption != policy.EncryptionOwnKey {
		return
	}
	weak := func(at schema.Place, what, hint string) {
		h.triggered[policy.EncryptionTooWeak] = true
		h.report(h.levelOf(policy.EncryptionTooWeak, h.r.Name, h.r.Kind), diag.Diagnostic{Code: diag.CodeEncryptionTooWeak, At: at.Line, Field: at.Field,
			Summary: fmt.Sprintf("%s, which needs %s: %s (%s), and %s", h.is(c), policy.EncryptionField, c.Encryption, c.File, what),
			Hint:    hint + h.anException(policy.EncryptionTooWeak, "")})
	}
	if len(h.does) > 0 && h.logKey == "" { // the same in each environment
		for _, l := range h.does[0].Logs {
			weak(h.logsAt, l.Name+" has a key of AWS's",
				nameAKey(c, keys, " under "+schema.LogsName+" in its connections")+"If it logs only what has a lower classification, say so there instead. ")
		}
	}
	if recorded := h.recorded(); len(recorded) > 0 {
		weak(h.tracesAt, "its traces are recorded"+h.where(recorded, false)+", which have a key of AWS's",
			fmt.Sprintf("X-Ray takes a key of your own only for a whole account and Region, so rdk gives traces none. Name an entry of a %s with %s: false, with %s under %s in its connections, or make one the default. "+
				"If its traces have only what has a lower classification, say so there instead. ", policy.Traces, schema.RecordField, policy.TraceField().Name, schema.TracesName))
	}
}

// encryption finds data whose classification asks for a key of the project's own, and that has one of AWS's. It is the
// same in each environment. Terraform's state is no finding, as it cannot have such a key: the README says so.
func (h *handler) encryption(c Class, keys map[string]parse.Definition) {
	if c.Encryption != policy.EncryptionOwnKey || len(h.does) == 0 {
		return
	}
	d := diag.Diagnostic{Code: diag.CodeEncryptionTooWeak,
		Summary: fmt.Sprintf("%s, which needs %s: %s (%s), and it has a key of AWS's", h.is(c), policy.EncryptionField, c.Encryption, c.File)}
	switch h.does[0].AtRest {
	case schema.AtRestAWSKey:
		d.Field = schema.EncryptionKey
		d.Hint = nameAKey(c, keys, "")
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
