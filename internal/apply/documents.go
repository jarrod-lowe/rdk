package apply

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/generate"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/kind/liveupdates"
	"github.com/jarrod-lowe/rdk/internal/kind/stepfunction"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/schemas"
	"github.com/jarrod-lowe/rdk/internal/settings"
)

// readDocuments reads the files that definitions name, such as an API's OpenAPI document,
// and puts what is in each with its definition. Everything after it depends on that, so as
// with a definition that does not parse, any problem is reported at once and alone. defs is
// not modified. A document can use the project's schemas, in set. If those are not right, usable is false, and a document
// that could use one waits: what is wrong in it could be only that.
func readDocuments(store repofs.Store, defs []parse.Definition, set schemas.Set, usable bool) ([]parse.Definition, []diag.Diagnostic) {
	out := slices.Clone(defs)
	var ds []diag.Diagnostic
	for i, d := range out {
		k, _ := kind.Lookup(d.Kind)
		r, ok := k.(kind.DocumentReader)
		if !ok {
			continue
		}
		user, usesSchemas := k.(kind.SchemaUser)
		if usesSchemas && !usable {
			continue
		}
		file, field := r.DocumentPath(d.Attrs)
		raw, err := store.ReadFile(file)
		if err != nil {
			summary, hint := fmt.Sprintf("%q is %q, and there is no such file", field, file), "write the path from the root of the repository, or create the file"
			if !errors.Is(err, fs.ErrNotExist) {
				summary, hint = fmt.Sprintf("%q is %q, which cannot be read: %v", field, file, err), "it has to be an ordinary file in this repository"
			}
			code := diag.CodeAPIDocumentUnreadable
			if d.Kind == stepfunction.Name {
				code = diag.CodeStepsUnreadable
			}
			ds = append(ds, diag.Diagnostic{Code: code, File: d.File, Field: field, Summary: summary, Hint: hint})
			continue
		}
		var attrs map[string]any
		var wrong []diag.Diagnostic
		if usesSchemas {
			attrs, wrong = user.WithDocumentAndSchemas(d.Attrs, raw, set.Raw())
		} else {
			attrs, wrong = r.WithDocument(d.Attrs, raw)
		}
		ds = append(ds, wrong...)
		out[i].Attrs = attrs
	}
	return out, ds
}

// giveTypes puts the input and output of each function that a definition calls with the
// function, as if its own definition had them, and reports those that say it themselves. A
// function that nothing in the definitions calls has to. defs is not modified.
func giveTypes(defs []parse.Definition) ([]parse.Definition, []diag.Diagnostic) {
	out := slices.Clone(defs)
	callers := generate.Callers(defs)
	// A connection with a mistake calls nothing yet. The resolver reports the mistake, and what the
	// function lacks because of it would only hide that.
	named := map[string]bool{}
	for _, d := range defs {
		k, _ := kind.Lookup(d.Kind)
		if _, calls := k.(kind.FunctionConnector); calls {
			for _, c := range d.Connections {
				named[c.Target] = true
			}
		}
		if d.Kind == stepfunction.Name { // the same for a step whose function has no connection
			for _, f := range stepfunction.Functions(d.Attrs) {
				named[f] = true
			}
		}
	}
	var ds []diag.Diagnostic
	for i, d := range out {
		if d.Kind != "lambda" {
			continue
		}
		given := map[string]string{}
		attrs := maps.Clone(d.Attrs)
		if c := callers[d.Name]; len(c) > 0 {
			given = map[string]string{"input": c[0].Input, "output": c[0].Output}
			attrs[schema.CalledBy] = c
		}
		for _, field := range []string{"input", "output"} {
			_, stated := attrs[field]
			switch typ := given[field]; {
			case typ != "" && stated:
				c := callers[d.Name][0]
				has := "each call has a method with types of its own"
				switch {
				case c.Kind == liveupdates.Name:
					has = "each channel has a method that says who may listen"
				case c.Input == lambda.ScheduleStart:
					has = "each schedule has a method that gets the time that the run was due"
				case c.Step != "":
					has = "each step has a method, and the steps file names its types"
				case !c.Message.IsZero():
					has = "each " + c.Kind + " has a method that gets one message, of the type that the " + c.Kind + " names"
				}
				ds = append(ds, diag.Diagnostic{Code: c.Stated, File: d.File, Field: field,
					Summary: fmt.Sprintf("%q is called by the %s %q, which gives it its types, so it cannot have an %s of its own", d.Name, c.Kind, c.Name, field),
					Hint:    "remove " + field + "; " + has + ", in handlers/" + d.Name + "/"})
				fallthrough
			case typ != "":
				attrs[field] = schema.TypeRef{AWS: typ}
			case !stated && !named[d.Name]:
				ds = append(ds, diag.Diagnostic{Code: diag.CodeMissingField, File: d.File, Field: field,
					Summary: fmt.Sprintf("kind lambda has required field %q, as no http-api, queue, schedule, stepfunction or live-updates names the function %q", field, d.Name),
					Hint:    fmt.Sprintf("write %s: { type: <Name> } for a type of your own, or { aws: <Name> } for one of AWS's; or if an http-api calls it, put x-rdk-function: %s in its document, and no input or output here; or if it handles a queue, or a schedule starts it, or steps of a stepfunction call it, name it under the connections of that; or if it decides who may listen to live-updates, put function: %s there. Then there is none here", field, d.Name, d.Name)})
			}
		}
		out[i].Attrs = attrs
	}
	return out, ds
}

// checkCalledFunctions checks each function that another definition calls: that it is one, that
// the calls fit together, that it answers in time in every environment, and that its limits can
// be used.
func checkCalledFunctions(defs []parse.Definition, given settings.Table, envs []naming.Environment) []diag.Diagnostic {
	byName := map[string]parse.Definition{}
	var functions []string
	for _, d := range defs {
		if d.Kind == "config" {
			continue // its name is the project's, and not a resource's
		}
		byName[d.Name] = d
		if d.Kind == "lambda" {
			functions = append(functions, d.Name)
		}
	}
	slices.Sort(functions)
	callers := generate.Callers(defs)
	var ds []diag.Diagnostic
	for _, name := range slices.Sorted(maps.Keys(callers)) {
		f, ok := byName[name]
		for i, c := range callers[name] {
			at := func(code, summary, hint string) {
				ds = append(ds, diag.Diagnostic{Code: code, File: c.File, At: c.Line, Field: c.Field, Summary: summary, Hint: hint})
			}
			if !ok || f.Kind != "lambda" {
				summary := fmt.Sprintf("there is no function called %q", name)
				if ok {
					summary = fmt.Sprintf("%q is not a function: its kind is %s", name, f.Kind)
				}
				hint := "add rdk/" + name + ".yaml, with kind: lambda"
				if near, ok := parse.Nearest(name, functions); ok {
					hint = fmt.Sprintf("did you mean %q?", near)
				} else if len(functions) > 0 {
					hint += ", or name one of the functions there are: " + strings.Join(functions, ", ")
				}
				at(c.Unknown, summary, hint)
				continue
			}
			first := callers[name][0]
			if c.Kind != first.Kind {
				hint := "give each a function of its own; they can share Go packages"
				if !first.Message.IsZero() && c.NoCaller { // sorted by name, so either can be the first
					hint = sendInstead(c, first.Name)
				} else if !c.Message.IsZero() && first.NoCaller {
					hint = sendInstead(first, c.Name)
				}
				at(diag.CodeFunctionCallersMixed, fmt.Sprintf("the %s %q cannot call the function %q, as the %s %q does: what it gets, and who sends it, would not be the same", c.Kind, c.Name, name, first.Kind, first.Name), hint)
				continue
			}
			if c.Step != "" {
				if summary, hint := stepClash(name, callers[name][:i], c); summary != "" {
					at(diag.CodeStepsFunction, summary, hint)
				}
			} else if c.Shared {
				if same := slices.IndexFunc(callers[name][:i], func(b generate.Caller) bool { return b.Method == c.Method }); same >= 0 {
					ds = append(ds, diag.Diagnostic{Code: diag.CodeQueueMethodClash, File: c.File, Field: "name",
						Summary: fmt.Sprintf("the method for %q would be %s, and so would that for %q", c.Name, c.Method, callers[name][same].Name),
						Hint:    "rename one of the two, so that they differ in more than dashes; or give each a function of its own"})
				}
				if same := slices.IndexFunc(callers[name][:i], func(b generate.Caller) bool {
					return clash(b.Message, c.Message)
				}); same >= 0 {
					ds = append(ds, diag.Diagnostic{Code: diag.CodeBadTypeRef, File: c.File, Field: c.MessageField,
						Summary: fmt.Sprintf("the type %q, and %q of the %s %q, would both be seeded into %s", c.Message.Type, callers[name][same].Message.Type, c.Kind, callers[name][same].Name, lambda.TypeFileName(c.Message.Type)),
						Hint:    "rename one of them so the two differ in more than capitalisation, or use one type for both"})
				}
			} else if i > 0 && c.Kind == liveupdates.Name {
				at(diag.CodeLiveUpdatesFunctionShared, fmt.Sprintf("the function %q decides who may listen to %q already, and it can do so for one definition", name, callers[name][0].Name),
					"put the channels of both in one definition, or give each a function; they can share Go packages")
				continue
			} else if i > 0 {
				at(diag.CodeAPIFunctionShared, fmt.Sprintf("the function %q answers calls of %q already, and a function belongs to one API", name, callers[name][0].Name),
					"give the two APIs a function each; they can share Go packages")
				continue
			}
			if i == 0 && c.Step != "" && len(f.Limits) > 0 {
				ds = append(ds, diag.Diagnostic{Code: diag.CodeLimitsNotAccepted, File: f.File, Field: "limits",
					Summary: fmt.Sprintf("the step function %q calls the function by itself, so there is no caller to limit", c.Name),
					Hint:    "remove limits, and connect the function only to what its steps need"})
			} else if i == 0 && c.NoCaller && len(f.Limits) > 0 {
				ds = append(ds, diag.Diagnostic{Code: diag.CodeLimitsNotAccepted, File: f.File, Field: "limits",
					Summary: fmt.Sprintf("the %s %q starts the function by itself, so there is no caller to limit", c.Kind, c.Name),
					Hint:    "remove limits, and connect the function only to what a run needs; or connect the schedule to a queue, whose messages say whose things each is about"})
			} else if i == 0 && c.Anyone && len(f.Limits) > 0 {
				ds = append(ds, diag.Diagnostic{Code: diag.CodeLimitsNotAccepted, File: f.File, Field: "limits",
					Summary: fmt.Sprintf("the function answers calls of the %s %q that are open to anyone: nobody has been checked, so no limit could say whose things a request may reach", c.Kind, c.Name),
					Hint:    "remove limits, and connect the function only to what anyone may see; or let the calls take a login token or a signature"})
			} else if i == 0 { // else it is the same again
				ds = append(ds, checkLimitsFrom(f, c)...)
			}
			if c.MaxTimeoutSeconds == 0 {
				continue
			}
			if slices.ContainsFunc(callers[name][:i], func(b generate.Caller) bool { return b.Name == c.Name }) {
				continue // another step of the same definition, for which it is the same again
			}
			ds = append(ds, tooSlow(f, c, given, envs)...)
		}
	}
	return ds
}

// clash says that two types of the user's would have one file. A schema's type has none.
func clash(a, b schema.TypeRef) bool {
	return a.Type != "" && b.Type != "" && a.Type != b.Type && lambda.TypeFileName(a.Type) == lambda.TypeFileName(b.Type)
}

// stepClash says why a function cannot have a method for a step beside those for the steps before it.
func stepClash(function string, before []generate.Caller, c generate.Caller) (summary, hint string) {
	for _, b := range before {
		if lambda.SnakeCase(b.Method) == lambda.SnakeCase(c.Method) {
			return fmt.Sprintf("the function %q would have the same method, or its file, for the step %q of %q and for %q of %q", function, c.Step, c.Name, b.Step, b.Name),
				"rename one of the steps, or give each a function of its own; they can share Go packages"
		}
		for _, old := range b.Types {
			for _, typ := range c.Types {
				if clash(old, typ) {
					return fmt.Sprintf("the type %q, and %q of the step %q, would both be seeded into %s", typ.Type, old.Type, b.Step, lambda.TypeFileName(typ.Type)),
						"rename one of them so the two differ in more than capitalisation, or use one type for both"
				}
			}
		}
	}
	return "", ""
}

// sendInstead is the hint for a function that handles a queue, and that a schedule starts or a step calls too.
func sendInstead(starts generate.Caller, queue string) string {
	if starts.Kind == stepfunction.Name {
		return fmt.Sprintf("let a step send to the queue %q in place of the call, with this in the connections of %q: { %s: [{ profile: send }] }; or give each a function of its own", queue, starts.Name, queue)
	}
	return fmt.Sprintf("connect the schedule to the queue %q in place of the function, with a message for it: connections of %q: { %s: [{ message: { ... } }] }; or give each a function of its own", queue, starts.Name, queue)
}

// checkTokens checks each login token that a definition asks for: that its user pool and its
// scope are there, and that someone can get such a token.
func checkTokens(defs []parse.Definition) []diag.Diagnostic {
	byName := map[string]parse.Definition{}
	var pools []string
	for _, d := range defs {
		if d.Kind == "config" {
			continue // its name is the project's, and not a resource's
		}
		byName[d.Name] = d
		if k, _ := kind.Lookup(d.Kind); isIssuer(k) {
			pools = append(pools, d.Name)
		}
	}
	slices.Sort(pools)
	var ds []diag.Diagnostic
	add := func(d diag.Diagnostic) {
		if !slices.ContainsFunc(ds, func(o diag.Diagnostic) bool { return o.Code == d.Code && o.File == d.File && o.Field == d.Field }) {
			ds = append(ds, d) // several calls can share a pool or a scope
		}
	}
	for _, d := range defs {
		k, _ := kind.Lookup(d.Kind)
		checker, ok := k.(kind.TokenChecker)
		if !ok {
			continue
		}
		for _, use := range checker.TokensOf(d.Attrs) {
			if use.File == "" {
				use.File = d.File // it is in a field, and not in a document
			}
			pool, there := byName[use.Pool]
			k, _ := kind.Lookup(pool.Kind)
			issuer, ok := k.(kind.TokenIssuer)
			if !ok {
				summary := fmt.Sprintf("there is no user pool called %q", use.Pool)
				if there {
					summary = fmt.Sprintf("%q is not a user pool: its kind is %s", use.Pool, pool.Kind)
				}
				hint := "add rdk/" + use.Pool + ".yaml, with kind: user-pool"
				if near, ok := parse.Nearest(use.Pool, pools); ok {
					hint = fmt.Sprintf("did you mean %q?", near)
				} else if len(pools) > 0 {
					hint += ", or name one of the user pools there are: " + strings.Join(pools, ", ")
				}
				add(diag.Diagnostic{Code: diag.CodeAPIUserPoolUnknown, File: use.File, At: use.PoolLine, Field: use.PoolField, Summary: summary, Hint: hint})
				continue
			}
			scopes := issuer.TokenScopes(pool.Attrs, "")
			i := slices.IndexFunc(scopes, func(s schema.TokenScope) bool { return s.Name == use.Scope })
			if i < 0 {
				var names []string
				for _, s := range scopes {
					names = append(names, s.Name)
				}
				add(diag.Diagnostic{Code: diag.CodePoolScopeUnknown, File: use.File, At: use.ScopeLine, Field: use.ScopeField,
					Summary: fmt.Sprintf("the user pool %q has no scope %q", use.Pool, use.Scope),
					Hint:    "write one by its name in the pool, without the project's: " + strings.Join(names, ", ") + ". Or add it to the pool's scopes"})
				continue
			}
			if len(scopes[i].Clients) == 0 {
				add(diag.Diagnostic{Code: diag.CodeAPIScopeNoClient, File: use.File, At: use.ScopeLine, Field: use.ScopeField,
					Summary: fmt.Sprintf("no client of the user pool %q may ask for the scope %q, so nobody could get such a token", use.Pool, use.Scope),
					Hint:    fmt.Sprintf("add %s to the scopes of a client in %s, or name a scope that a client has", use.Scope, "rdk/"+pool.File)})
			}
		}
	}
	return ds
}

func isIssuer(k kind.Kind) bool {
	_, ok := k.(kind.TokenIssuer)
	return ok
}

// checkLimitsFrom reports a limit whose value the function's caller never has: it would
// refuse everyone. The lambda kind reports one from the input.
func checkLimitsFrom(f parse.Definition, c generate.Caller) []diag.Diagnostic {
	var ds []diag.Diagnostic
	hint := "take the value from a field of the message, as in input.account"
	switch {
	case slices.Contains(c.LimitsFrom, string(offer.FromCaller)):
		hint = "a role signs its calls: take the value from caller, as in caller.role, or from path, as in path.id, for what the call is about"
	case slices.Contains(c.LimitsFrom, string(offer.FromToken)):
		hint = "its calls take a login token: take the value from token, as in token.sub"
	}
	check := func(field string, v offer.LimitValue) {
		add := func(summary, hint string) {
			ds = append(ds, diag.Diagnostic{Code: diag.CodeLimitInputMismatch, File: f.File, Field: field, Summary: summary, Hint: hint})
		}
		if v.Source == offer.FromInput {
			return
		}
		allowed := slices.Contains(c.LimitsFrom, string(v.Source))
		switch {
		case allowed && v.Source == offer.FromPath:
			if summary, hint := noPathVariable(v.Detail, c.PathVariables); summary != "" {
				add(fmt.Sprintf("%q has %q, and %s", field, v.From(), summary), hint)
			}
		case allowed:
		case v.Source == offer.FromPath && slices.Contains(c.LimitsFrom, string(offer.FromToken)):
			add(fmt.Sprintf("%q has %q, and the calls of the function take a login token: a person can type any path, so it cannot hold them to what is theirs", field, v.From()),
				"take the value from token, as in token.sub, or from rows, for an id in the person's own rows of a table; path is only for calls that roles sign")
		default:
			add(fmt.Sprintf("%q has %q, and a caller of the %s %q never has that", field, v.From(), c.Kind, c.Name), hint)
		}
	}
	for _, l := range f.Limits {
		for _, v := range l.Values {
			field := "limits." + l.Name + ".values." + v.Name
			if v.Source != offer.FromRows {
				check(field+".from", v)
				continue
			}
			for _, of := range v.Rows.Values { // whose rows they are
				check(field+".partition", of)
			}
		}
	}
	return ds
}

// noPathVariable says why a limit cannot use a variable of a path: it is no whole segment in any
// path of the function's calls. It is "" if it is one.
func noPathVariable(name string, there []string) (summary, hint string) {
	if slices.Contains(there, name) {
		return "", ""
	}
	whole := slices.DeleteFunc(slices.Clone(there), func(v string) bool { return strings.HasSuffix(v, "+") })
	hint = "no path of the function's calls has a variable that is one whole segment: add one to the OpenAPI document, such as {" + name + "}"
	if len(whole) > 0 {
		hint = "the variables of its calls are " + strings.Join(whole, ", ") + ": use one, or add {" + name + "} to a path in the OpenAPI document"
	}
	if best, near := parse.Nearest(name, whole); near {
		hint = fmt.Sprintf("did you mean %q?", "path."+best)
	}
	if slices.Contains(there, name+"+") {
		return "the function's calls have it only as {" + name + "+}, which takes the rest of the path and can have several segments", hint
	}
	return "no call of the function has {" + name + "} in its path", hint
}

// tooSlow reports a function that may run for longer than the API that calls it waits.
func tooSlow(f parse.Definition, c generate.Caller, given settings.Table, envs []naming.Environment) []diag.Diagnostic {
	most, does := c.MaxTimeoutSeconds, fmt.Sprintf("answers calls of the API %q, which waits %d seconds for an answer", c.Name, c.MaxTimeoutSeconds)
	if c.Step != "" {
		does = fmt.Sprintf("does steps of %q, whose jobs end after %d seconds", c.Name, most)
	}
	types := typesOf(envs)
	for _, s := range given.All(f.Name) {
		if s.Name != "timeout_seconds" {
			continue
		}
		var over []string
		longest := 0
		for _, typ := range types {
			if n, _ := given.Why(f, s, typ)[0].Value.(int); n > most {
				over, longest = append(over, typ), max(longest, n)
			}
		}
		slices.Sort(over)
		if len(over) > 0 {
			return []diag.Diagnostic{{Code: diag.CodeAPIFunctionTimeout, File: f.File, Field: s.Name,
				Summary: fmt.Sprintf("%q %s, and it may run for %d in an environment of the type %s", f.Name, does, longest, strings.Join(over, ", ")),
				Hint:    fmt.Sprintf("set timeout_seconds to %d or less, here or in the policy that gives it; give work that takes longer to another function", most)}}
		}
	}
	return nil
}
