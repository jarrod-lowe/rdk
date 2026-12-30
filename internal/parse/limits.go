package parse

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// limitsField is the reserved field name for what one caller of a definition may do. As
// for connectionsField, parse owns its shape, and the kind only says (by implementing
// kind.Limiter) whether it may be used.
const limitsField = "limits"

// Limit is one entry of `limits:`. The resolver checks its settings, as for a Connection.
type Limit struct {
	Name, Description string
	Values            []offer.LimitValue // sorted by name
	Allow             []Connection       // sorted by target, then by entry
	Line              int                // of its name in the file; 0 when unknown
}

// HasRowLimits says whether a limit of the definition has a value from the rows of a table.
func (d Definition) HasRowLimits() bool {
	return slices.ContainsFunc(d.Limits, func(l Limit) bool { return offer.HasRows(l.Values) })
}

// The rules for names of values, claims and fields. A name has to be good for a placeholder
// (package lambdalimits has the same rule), and none may be able to end one.
var (
	valueNamePattern  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*$`)
	claimPattern      = regexp.MustCompile(`^[!-~]+$`)
	pathPattern       = regexp.MustCompile(`^[A-Za-z0-9._-]+$`) // as in package openapi
	inputFieldPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)
)

// Placeholder is where a caller's value goes in a setting of a limit: ${name}.
var Placeholder = regexp.MustCompile(`\$\{([^{}]*)\}`)

const limitsExample = "write limits: { <name>: { description: <words>, values: { user: { from: token.sub } }, allow: { <target>: [ { <setting>: <value> } ] } } }"

// parseLimits checks the shape of a definition's `limits`, and where each value comes from.
// Everything is visited in sorted order, for the same reason as in parseConnections.
func parseLimits(file string, raw any, yaml []byte) ([]Limit, error) {
	bad := func(field, format string, args ...any) error {
		return diag.New(diag.Diagnostic{
			Code: diag.CodeBadLimits, File: file, Field: field,
			Summary: fmt.Sprintf("%q "+format, append([]any{field}, args...)...),
			Hint:    limitsExample,
		})
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, bad(limitsField, "must be a mapping of names to limits, got %s", showValue(raw))
	}
	if len(m) == 0 {
		return nil, bad(limitsField, "has no limits: add one, or remove it")
	}
	lines := keyLines(yaml, limitsField)
	var out []Limit
	for _, name := range slices.Sorted(maps.Keys(m)) {
		field := limitsField + "." + name
		if !identifierPattern.MatchString(name) {
			return nil, bad(field, "is not a legal name; names are lowercase letters, digits and dashes, starting with a letter and not ending with a dash")
		}
		entry, ok := m[name].(map[string]any)
		if !ok {
			return nil, bad(field, "must be a mapping, got %s", showValue(m[name]))
		}
		words := maps.Clone(entry)
		delete(words, "values")
		delete(words, "allow")
		attrs, err := checkFields(file, field, fmt.Sprintf("field %q", field), []schema.Field{
			{Name: "description", Type: schema.StringType, Required: true, Description: "what a caller may do, in words", Example: "The caller's own folder"},
		}, words, "values", "allow")
		if err != nil {
			return nil, err
		}
		limit := Limit{Name: name, Line: lines[name]}
		limit.Description, _ = attrs["description"].(string)

		if _, there := entry["allow"]; !there {
			return nil, diag.New(diag.Diagnostic{
				Code: diag.CodeMissingField, File: file, Field: field + ".allow",
				Summary: fmt.Sprintf("field %q has required field %q — what the caller may do, by connection", field, field+".allow"),
				Hint:    "example: { uploads: [ { profile: read-only } ] }",
			})
		}
		if values, there := entry["values"]; there {
			if limit.Values, err = parseLimitValues(file, field+".values", values, bad); err != nil {
				return nil, err
			}
		}
		limit.Allow, err = parseEntries(file, field+".allow", entry["allow"], keyLines(yaml, limitsField, name, "allow"), bad, func(target string, entries int) error {
			if entries == 0 {
				return bad(field+".allow."+target, "has no entries: write `- {}` to take the target's defaults, or remove it")
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		if len(limit.Allow) == 0 {
			return nil, bad(field+".allow", "allows nothing: name one or more of the connections")
		}
		out = append(out, limit)
	}
	return out, nil
}

func parseLimitValues(file, field string, raw any, bad func(field, format string, args ...any) error) ([]offer.LimitValue, error) {
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, bad(field, "must be a mapping of names to where each comes from, got %s", showValue(raw))
	}
	if len(m) == 0 {
		return nil, bad(field, "has no value: add one, or leave values out, for a limit that is the same for every caller")
	}
	var out []offer.LimitValue
	for _, name := range slices.Sorted(maps.Keys(m)) {
		at := field + "." + name
		if !valueNamePattern.MatchString(name) {
			return nil, bad(at, "is not a name for a value: a letter, and then letters, digits, _ and -")
		}
		entry, ok := m[name].(map[string]any)
		if !ok {
			return nil, bad(at, "must say where the value comes from, as in { from: token.sub }, got %s", showValue(m[name]))
		}
		if entry["from"] == string(offer.FromRows) {
			if offer.HasRows(out) {
				return nil, bad(at, "is a second value from rows, and a limit can have one: the function's code names one id")
			}
			rows, err := limitRows(file, at, name, entry, bad)
			if err != nil {
				return nil, err
			}
			out = append(out, offer.LimitValue{Name: name, Source: offer.FromRows, Rows: rows})
			continue
		}
		entry = maps.Clone(entry)
		for _, f := range rowFields {
			if entry["from"] == nil {
				delete(entry, f.Name) // the error is that there is no from
			}
			if _, there := entry[f.Name]; there {
				return nil, diag.New(diag.Diagnostic{
					Code: diag.CodeUnknownField, File: file, Field: at + "." + f.Name,
					Summary: fmt.Sprintf("field %q is only for a value with `from: rows`", at+"."+f.Name),
					Hint:    "remove it, or write from: rows, for the ids in the caller's own rows of a table",
				})
			}
		}
		attrs, err := checkFields(file, at, fmt.Sprintf("field %q", at), []schema.Field{
			{Name: "from", Type: schema.StringType, Required: true, Description: "where the value comes from", Example: "token.sub"},
		}, entry)
		if err != nil {
			return nil, err
		}
		value, err := limitSource(file, at+".from", attrs["from"].(string))
		if err != nil {
			return nil, err
		}
		value.Name = name
		out = append(out, value)
	}
	return out, nil
}

// rowFields are the fields of a value beside `from: rows`. The longest keys are DynamoDB's.
var rowFields = []schema.Field{
	{Name: "in", Type: schema.IdentifierType, Required: true, Description: "the table that has the rows", Example: "main"},
	{Name: "partition", Type: schema.StringType, Required: true, InLimit: true, MaxLen: 2048,
		Description: "the partition key of the caller's own rows", Example: "LOGIN#${token.sub}"},
	{Name: "sort", Type: schema.StringType, Required: true, InLimit: true, MaxLen: 1024,
		Description: "the sort key of such a row, which ends with the value", Example: "ACCT#${account}"},
}

// limitRows reads the rest of a value with `from: rows`. The kind checks what is beside the
// placeholders, and the resolver the table.
func limitRows(file, at, name string, entry map[string]any, bad func(field, format string, args ...any) error) (*offer.LimitRows, error) {
	entry = maps.Clone(entry)
	delete(entry, "from")
	attrs, err := checkWithPlaceholders(file, at, fmt.Sprintf("field %q", at), rowFields, entry)
	if err != nil {
		return nil, err
	}
	rows := &offer.LimitRows{}
	rows.In, _ = attrs["in"].(string)
	rows.Partition, _ = attrs["partition"].(string)
	sort, _ := attrs["sort"].(string)

	start, ends := strings.CutSuffix(sort, "${"+name+"}")
	if !ends || start == "" || Placeholder.MatchString(start) {
		return nil, bad(at+".sort", "must be how the sort key starts, and then ${%s} and nothing else, as in ACCT#${%s}", name, name)
	}
	rows.Sort = start

	for _, m := range Placeholder.FindAllStringSubmatch(rows.Partition, -1) {
		if slices.ContainsFunc(rows.Values, func(v offer.LimitValue) bool { return v.Name == m[1] }) {
			continue
		}
		v, err := limitSource(file, at+".partition", m[1])
		if err != nil {
			return nil, err
		}
		if v.Source == offer.FromPath {
			return nil, diag.New(diag.Diagnostic{
				Code: diag.CodeLimitSourceUnknown, File: file, Field: at + ".partition",
				Summary: fmt.Sprintf("%q cannot have %q: the rows have to be the caller's own, and a path is what the caller types", at+".partition", m[1]),
				Hint:    "use what says who the caller is, such as ${caller.role}; for the value in the path itself, write from: " + m[1] + " without rows",
			})
		}
		v.Name = m[1]
		rows.Values = append(rows.Values, v)
	}
	if len(rows.Values) == 0 {
		return nil, bad(at+".partition", "has no value of the caller, so the rows would be the same for all: put one in, such as ${token.sub}")
	}
	slices.SortFunc(rows.Values, func(a, b offer.LimitValue) int { return strings.Compare(a.Name, b.Name) })
	return rows, nil
}

// limitSource reads a value's `from`, or a placeholder of a partition key.
func limitSource(file, field, from string) (offer.LimitValue, error) {
	source, detail, _ := strings.Cut(from, ".")
	fail := func(why, hint string) (offer.LimitValue, error) {
		return offer.LimitValue{}, diag.New(diag.Diagnostic{
			Code: diag.CodeLimitSourceUnknown, File: file, Field: field,
			Summary: fmt.Sprintf("%q cannot be %q: %s", field, from, why), Hint: hint,
		})
	}
	v := offer.LimitValue{Source: offer.LimitSource(source), Detail: detail}
	switch v.Source {
	case offer.FromToken:
		if !claimPattern.MatchString(detail) {
			return fail("it names no claim of the token", "write token. and the claim, as in token.sub")
		}
	case offer.FromCaller:
		if detail != "role" {
			return fail("only the caller's role is known for certain", "write caller.role; whoever assumes a role chooses the name of the session")
		}
	case offer.FromInput:
		if !inputFieldPattern.MatchString(detail) {
			return fail("it names no field at the top level of the input", "write input. and one name, as it is in the JSON")
		}
	case offer.FromPath:
		if name, all := strings.CutSuffix(detail, "+"); all && pathPattern.MatchString(name) {
			return fail("a variable that takes the rest of the path can have several segments, and so reach more than one thing", "name a variable that is one whole segment, as in path.id for {id}")
		}
		if !pathPattern.MatchString(detail) {
			return fail("it names no variable of a path", "write path. and the variable's name, as in path.id for {id}")
		}
	case offer.FromRows:
		return fail("rows takes no second part, and is only for a value itself",
			"write { from: rows, in: <table>, partition: \"LOGIN#${token.sub}\", sort: \"ACCT#${<the value's name>}\" }")
	default:
		return fail("there is no such source"+didYouMean(source, []string{"token", "caller", "input", "path", "rows"}),
			"write token.<claim>, caller.role or input.<field>, path.<variable> for calls that roles sign, or rows for an id in the caller's rows of a table; a query, a header and a body are what the caller types, so none can say who it is")
	}
	return v, nil
}

// ValidateLimitSettings is ValidateSettings for an entry of a limit: a setting that the
// target marks (schema.Field.InLimit) may hold placeholders, in each item if it is a list. The
// other rules for the setting apply to it with an x in place of each. Whether the values exist
// is not checked.
func ValidateLimitSettings(file, prefix string, fields []schema.Field, doc map[string]any) (map[string]any, error) {
	return checkWithPlaceholders(file, prefix, "this entry", fields, doc)
}

func checkWithPlaceholders(file, prefix, subject string, fields []schema.Field, doc map[string]any) (map[string]any, error) {
	fields = slices.Clone(fields)
	filled := maps.Clone(doc)
	repeats := map[string]schema.Field{}
	for i, f := range fields {
		if !f.InLimit {
			continue
		}
		switch given := doc[f.Name].(type) {
		case string:
			filled[f.Name] = Placeholder.ReplaceAllString(given, "x")
		case []any:
			items := slices.Clone(given)
			for j, item := range items {
				if text, ok := item.(string); ok {
					items[j] = Placeholder.ReplaceAllString(text, "x")
				}
			}
			filled[f.Name] = items
			// Two items can differ only in their placeholders.
			repeats[f.Name] = f
			fields[i].Unique = false
		}
	}
	out, err := checkFields(file, prefix, subject, fields, filled)
	if err != nil {
		return nil, err
	}
	for _, f := range fields {
		if _, given := doc[f.Name]; !given || !f.InLimit {
			continue
		}
		asWritten := Texts(doc[f.Name])
		list, isList := repeats[f.Name]
		if !isList {
			out[f.Name] = asWritten[0]
			continue
		}
		list.Name = prefix + "." + f.Name
		if err := checkRepeats(file, list, asWritten); err != nil {
			return nil, err
		}
		out[f.Name] = asWritten
	}
	return out, nil
}

// Texts is what a setting says that can hold placeholders: its text, or those of a list, as
// a file has them or as they are once checked. Any other setting has none.
func Texts(setting any) []string {
	switch s := setting.(type) {
	case string:
		return []string{s}
	case []string:
		return s
	case []any:
		var out []string
		for _, item := range s {
			if text, ok := item.(string); ok {
				out = append(out, text)
			}
		}
		return out
	}
	return nil
}
