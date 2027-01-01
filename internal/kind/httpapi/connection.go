package httpapi

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/openapi"
	"github.com/jarrod-lowe/rdk/internal/openapi/apidiff"
	"github.com/jarrod-lowe/rdk/internal/perm"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// API is what a connection has to know of an API: one of this project's, or another's (DD-48).
// The rules for both are here, so that they cannot differ.
type API struct {
	// Copies are the API's documents. One of another project's can have one for each type of
	// environment, and a connection is the same in all of them.
	Copies []Copy
	// Theirs is true for another project's API, whose document nobody here can change.
	Theirs bool
	// MaxURL is the most characters that the address can have.
	MaxURL int
}

// Copy is one document of an API, and the file that has it.
type Copy struct {
	File     string
	Document *openapi.Document
}

// change is what to do about the document: ours for an API of this project's, or theirs.
func (a API) change(ours, theirs string) string {
	if a.Theirs {
		return theirs
	}
	return ours
}

const (
	callsSetting = "calls"
	whereSetting = "where"

	// maxValue is over any ID that is made, and keeps a policy short.
	maxValue = 128
)

// plainValue is a text that is one segment of a path, that means only itself in an IAM policy,
// and that is the same in an address: no *, ?, $ or slash, no escape, and not . or .., which a
// client takes out.
var plainValue = regexp.MustCompile(`^[A-Za-z0-9._~-]*[A-Za-z0-9_~-][A-Za-z0-9._~-]*$`)

const (
	// OutputARN and OutputURL are the outputs that the module of any kind of API has for the
	// consumers of a connection. The address is the one to give to others, which is the API's own
	// name if it has one (DD-69).
	OutputARN = "execution_arn"
	OutputURL = "url"
	// OutputCanaryURL is the address of the stage for new versions (DD-86), which only an API of this project's has.
	OutputCanaryURL = "canary_url"
	// outputAWSURL is AWS's own address, which only an API of this project's has.
	outputAWSURL = "aws_url"
)

// ValueURL is the offer's name for the API's address.
const ValueURL = "url"

// ConnectionOffer is what any kind of API offers.
func ConnectionOffer(description string) offer.Offer {
	return offer.Offer{
		Description: description,
		Requires:    []offer.Capability{offer.Principal},
		Settings: []schema.Field{
			{Name: callsSetting, Type: schema.ListType, LessSafe: schema.NoneLessSafe, Required: true, Unique: true, NotEmpty: true,
				Description: "The calls, by the operationId that each has in the API's OpenAPI document.",
				Example:     "[listThreads, modifyThreads]",
				Item:        &schema.Field{Type: schema.StringType, Description: "The operationId of one call.", Example: "listThreads"}},
			{Name: whereSetting, Type: schema.MapType, LessSafe: schema.NoneLessSafe,
				Description: "The one value that a variable in the calls' paths may have, by the variable's name: AWS refuses a request with another. Every call that is named must have the variable. The default is any value.",
				Example:     "{ type: email }",
				KeyPattern:  `^[A-Za-z0-9._-]+$`, KeyPatternHint: "the name of a variable in a path, without its braces",
				Item: &schema.Field{Type: schema.StringType, MaxLen: maxValue, Pattern: plainValue.String(), PatternHint: "one part of a path: letters, digits and - . _ ~ only, and not only dots",
					Description: "The value.", Example: "email"}},
		},
	}
}

// ConnectionEdge says what a connection to any kind of API means.
func ConnectionEdge() offer.Edge {
	return offer.Edge{Type: "call", Description: "makes calls to", Data: offer.DataBothWays, Carries: offer.CarriesData}
}

func asked(settings map[string]any) []string {
	calls, _ := settings[callsSetting].([]string)
	return calls
}

// Where is the values that a connection with these settings gives to variables of its calls'
// paths, by the variable's name.
func Where(settings map[string]any) map[string]string {
	given, _ := settings[whereSetting].(map[string]any)
	out := make(map[string]string, len(given))
	for name, v := range given {
		out[name], _ = v.(string) // "" is not a value: see misfitOf
	}
	return out
}

// misfit is a value in where that one of the calls cannot have.
type misfit struct {
	variable, call string
	rest           bool // the variable takes the rest of the path
	value          bool // it is the value that is wrong, whatever the call
	login          bool // the call takes a login token, so no policy limits it
	open           bool // anyone may make the call, so no policy limits it
}

// misfitOf is the first of where, by name, that does not fit every call that is asked for.
func misfitOf(calls []openapi.Call, asked []string, where map[string]string) *misfit {
	for _, name := range slices.Sorted(maps.Keys(where)) {
		if !plainValue.MatchString(where[name]) {
			return &misfit{variable: name, value: true}
		}
		for _, c := range calls {
			parts := strings.Split(c.Path, "/")
			if c.Auth.Check != openapi.AuthIAM && slices.Contains(asked, c.OperationID) {
				return &misfit{variable: name, call: c.OperationID, login: c.Auth.Check == openapi.AuthToken, open: c.Auth.Check == openapi.AuthOpen}
			}
			if !slices.Contains(asked, c.OperationID) || slices.Contains(parts, "{"+name+"}") {
				continue
			}
			return &misfit{variable: name, call: c.OperationID, rest: slices.Contains(parts, "{"+name+"+}")}
		}
	}
	return nil
}

// Named is the calls that a connection with these settings may make, in the order of the first
// document, for a kind that generates code for them. They are the same in all the documents.
func (a API) Named(settings map[string]any) ([]openapi.Call, error) {
	named := asked(settings)
	if len(a.Copies) == 0 {
		return nil, errors.New("there is no OpenAPI document")
	}
	calls := slices.DeleteFunc(slices.Clone(a.Copies[0].Document.Calls), func(c openapi.Call) bool { return !slices.Contains(named, c.OperationID) })
	if len(calls) != len(named) {
		return nil, fmt.Errorf("the document has %d of the calls %v", len(calls), named)
	}
	return calls, nil
}

// Asked is the operationIds that a connection with these settings names.
func Asked(settings map[string]any) []string { return asked(settings) }

// refusal is why what connects cannot make the call, though the document has it. A call of this
// project's has one of two checks, or is open by name. Another's can have anything.
func (a API) refusal(c openapi.Call, file, may string) *schema.FieldError {
	switch {
	case c.Auth.Check == openapi.AuthToken:
		return &schema.FieldError{Code: diag.CodeConnectionCallToken,
			Summary: fmt.Sprintf("is %q, which takes a login token, and what connects here signs with a role and has none", c.OperationID),
			Hint: may + "; for the same work, " + a.change("add a call to "+file+" with x-rdk-auth: iam and another function, which can share Go packages",
				"ask the API's owner for a call that takes a signed request")}
	case c.Auth.Check == openapi.AuthOpen:
		return &schema.FieldError{Code: diag.CodeConnectionCallOpen,
			Summary: fmt.Sprintf("is %q, which anyone may make, so there is no leave to give", c.OperationID),
			Hint:    may + "; an open call needs only the API's address, which a connection to one of those gives, and so does an external-addresses"}
	case c.Auth.Unknown == openapi.UnknownOpen:
		return &schema.FieldError{Code: diag.CodeConnectionCallOpen,
			Summary: fmt.Sprintf("is %q, which asks nothing of its caller, so there is no leave to give", c.OperationID),
			Hint:    may + "; an open call needs only the API's address, which an external-addresses can give"}
	case c.Auth.Unknown == openapi.UnknownSeveral:
		return &schema.FieldError{Code: diag.CodeConnectionCallSecurity,
			Summary: fmt.Sprintf("is %q, which has several schemes in its security, and rdk cannot tell that a signed request is enough", c.OperationID),
			Hint:    may + "; ask the API's owner for a call with one scheme"}
	}
	return &schema.FieldError{Code: diag.CodeConnectionCallSecurity,
		Summary: fmt.Sprintf("is %q, whose security rdk does not know", c.OperationID),
		Hint:    may + "; what rdk can meet is a signed request, which a document has as a scheme with type: http and scheme: aws4-hmac-sha256"}
}

// forTests reports whether what connects can name the calls of this API that need no policy: tests
// can, those for a login with a test login of the project's own user pool (DD-49), and those that
// are open to anyone.
func (a API) forTests(consumer []offer.Capability) bool {
	return !a.Theirs && offer.Has(consumer, offer.TestLogin)
}

// known checks that every copy has the calls, and that a role can make them, or for tests, a login
// or anyone.
func (a API) known(calls []string, tests bool) *schema.FieldError {
	can := func(c openapi.Call) bool {
		return c.Auth.Check == openapi.AuthIAM || tests && (c.Auth.Check == openapi.AuthToken || c.Auth.Check == openapi.AuthOpen)
	}
	for _, copied := range a.Copies {
		var ids []string
		for _, c := range copied.Document.Calls {
			if can(c) {
				ids = append(ids, short(c.OperationID))
			}
		}
		slices.Sort(ids)
		may := "the calls that a role can make are " + strings.Join(ids, ", ")
		if tests {
			may = "the calls are " + strings.Join(ids, ", ")
		}
		if len(ids) == 0 {
			may = "no call of this API takes a signed request, so a role can make none"
		}
		for i, id := range calls {
			var fe *schema.FieldError
			if at := slices.IndexFunc(copied.Document.Calls, func(c openapi.Call) bool { return c.OperationID == id }); at >= 0 {
				if can(copied.Document.Calls[at]) {
					continue
				}
				fe = a.refusal(copied.Document.Calls[at], copied.File, may)
			} else {
				fe = &schema.FieldError{Code: diag.CodeConnectionCallUnknown, Summary: fmt.Sprintf("is %q, and no call in %s has that operationId", id, copied.File),
					Hint: may + a.change("", "; if it is a new call, run rdk fetch")}
			}
			if fe != nil {
				fe.Field = fmt.Sprintf("%s[%d]", callsSetting, i)
				return fe
			}
		}
	}
	return nil
}

// short is an operationId for a list of them. Another project's can be any text.
func short(id string) string {
	if len(id) > 80 || strings.ContainsFunc(id, func(r rune) bool { return r < ' ' || r > '~' }) {
		return fmt.Sprintf("%.80q", id)
	}
	return id
}

// same checks that the calls are the same in every copy: the code that makes them, and the
// policy, are one for all environments.
func (a API) same(calls []string) *schema.FieldError {
	for _, other := range a.Copies[min(1, len(a.Copies)):] {
		first := a.Copies[0]
		found, err := apidiff.Compare(first.Document.Published, other.Document.Published, calls)
		if err != nil {
			return &schema.FieldError{Code: diag.CodeInternal, Summary: "could not be compared: " + err.Error(), Hint: "this is an rdk bug: report it"}
		}
		if len(found.Changed) > 0 {
			return &schema.FieldError{Code: diag.CodeConnectionCallDiffers, Field: callsSetting,
				Summary: fmt.Sprintf("names a call that is not the same in every type of environment. From %s to %s, %s", first.File, other.File, strings.Join(found.Changed, "; ")),
				Hint:    "wait until the API is the same in both, name only calls that are, or run rdk fetch if a copy is old"}
		}
	}
	return nil
}

func (a API) access(calls []string, where map[string]string) (access, *blocked) {
	var others [][]openapi.Call
	for _, c := range a.Copies[1:] {
		others = append(others, c.Document.Calls)
	}
	return accessTo(a.Copies[0].Document.Calls, calls, where, others...)
}

// misfit is misfitOf for a call that is the same in every copy.
func (a API) misfit(calls []string, where map[string]string) *misfit {
	return misfitOf(a.Copies[0].Document.Calls, calls, where)
}

// Check refuses calls that the API does not have, and those that a role cannot be given without
// others.
func (a API) Check(target string, settings map[string]any, consumer []offer.Capability) *schema.FieldError {
	calls := asked(settings)
	if fe := a.known(calls, a.forTests(consumer)); fe != nil {
		return fe
	}
	if fe := a.same(calls); fe != nil {
		return fe
	}
	var names []string
	for _, c := range a.Copies {
		names = append(names, c.File)
	}
	file := strings.Join(names, " and ")
	where := Where(settings)
	if _, given := settings[whereSetting]; given && len(where) == 0 {
		return &schema.FieldError{Code: diag.CodeEmptyField, Field: whereSetting, Summary: "is empty", Hint: "give a variable its value, such as { type: email }, or remove it: without it a variable can have any value"}
	}
	if m := a.misfit(calls, where); m != nil {
		return m.problem(a, file)
	}
	leave, stopped := a.access(calls, where)
	if stopped != nil && stopped.never {
		other := fmt.Sprintf("the call %q", stopped.other)
		if stopped.other == "" {
			other = "GET " + openapi.PublishedPath + ", which rdk adds"
		}
		return &schema.FieldError{Code: diag.CodeConnectionCallsOverlap, Field: whereSetting,
			Summary: fmt.Sprintf("leaves nothing of the call %q, as every request with these values goes to %s", stopped.call, other),
			Hint:    "a path with that text in it comes before one with a variable; name the other call instead if a role can make it, or give another value"}
	}
	if stopped != nil && stopped.other == stopped.call {
		return &schema.FieldError{Code: diag.CodeConnectionCallsOverlap, Field: whereSetting,
			Summary: fmt.Sprintf("would also allow the call %q with other values, as AWS compares paths by pattern, and denying those would block some requests that are asked for", stopped.call),
			Hint: fmt.Sprintf("remove %q if any value is fine; or %s, so that no other variable is before this one", whereSetting,
				a.change("change the path in "+file, "ask the API's owner to change the path"))}
	}
	if stopped != nil {
		return &schema.FieldError{Code: diag.CodeConnectionCallsOverlap, Field: callsSetting,
			Summary: fmt.Sprintf("would also allow the call %q of %q, as AWS compares paths by pattern, and denying it would block some requests for %q", stopped.other, target, stopped.call),
			Hint: fmt.Sprintf("name %q too, if it may make that call; or %s, so that they differ in a part that is not a variable", stopped.other,
				a.change("change one of the two paths in "+file, "ask the API's owner to change one of the two paths"))}
	}
	if n := leave.size(); n > perm.MaxInline {
		return &schema.FieldError{Code: diag.CodePermissionsTooLarge, Field: callsSetting,
			Summary: fmt.Sprintf("needs a policy of about %d characters, and IAM takes %d for all of a role's own policies together", n, perm.MaxInline),
			Hint:    "name fewer calls, or give a part of them to another function; one call that takes any method counts as seven"}
	}
	return nil
}

// problem says what is wrong with the setting.
func (m misfit) problem(api API, file string) *schema.FieldError {
	field := whereSetting + "." + m.variable
	switch {
	case m.value:
		return &schema.FieldError{Code: diag.CodeFieldBadFormat, Field: field, Summary: "is not one plain part of a path", Hint: "use letters, digits and - . _ ~ only, and not only dots"}
	case m.login:
		return &schema.FieldError{Code: diag.CodeConnectionWhereVariable, Field: field,
			Summary: fmt.Sprintf("cannot limit the call %q, which takes a login token: AWS checks the token's scope, and not the path", m.call),
			Hint:    "remove " + whereSetting + ", or name only calls that a role signs"}
	case m.open:
		return &schema.FieldError{Code: diag.CodeConnectionWhereVariable, Field: field,
			Summary: fmt.Sprintf("cannot limit the call %q, which anyone may make: AWS checks nothing there, and not the path either", m.call),
			Hint:    "remove " + whereSetting + ", or name only calls that a role signs"}
	case m.rest:
		return &schema.FieldError{Code: diag.CodeConnectionWhereVariable, Field: field,
			Summary: fmt.Sprintf("is for a variable that takes the rest of the path in the call %q, and only one that takes a single part can have a fixed value", m.call),
			Hint:    "remove it, or " + api.change("give the API a call with a path of its own for this, in "+file, "ask its owner for a call with a path of its own for this")}
	}
	return &schema.FieldError{Code: diag.CodeConnectionWhereVariable, Field: field,
		Summary: fmt.Sprintf("is for a variable that the path of the call %q does not have, so that call would not be limited", m.call),
		Hint:    "correct the name to one in the paths in " + file + ", or name only calls that have it"}
}

// size is about how many characters the policy has, with the longest ARN of an API.
func (a access) size() int {
	n := 200 // what is around the resources
	for _, r := range slices.Concat(a.allow, a.deny) {
		n += len(`"arn:aws-us-gov:execute-api::123456789012:abcdefghij//",`) + naming.MaxRegionLength + len(stage) + len(r)
	}
	return n
}

// Effects is what a connection gives: the calls, a denial of what those would reach besides,
// and the API's address.
func (a API) Effects(target string, settings map[string]any, consumer []offer.Capability) ([]offer.Effect, error) {
	calls := asked(settings)
	if fe := a.known(calls, a.forTests(consumer)); fe != nil {
		return nil, fmt.Errorf("%s of the connection to %q %s", fe.Field, target, fe.Summary)
	}
	where := Where(settings)
	if _, given := settings[whereSetting]; given && len(where) == 0 {
		return nil, fmt.Errorf("%q of the connection to %q could not be read", whereSetting, target)
	}
	if m := a.misfit(calls, where); m != nil {
		return nil, fmt.Errorf("the value of %q does not fit the calls %v of %q", m.variable, calls, target)
	}
	may, stopped := a.access(calls, where)
	if stopped != nil {
		return nil, fmt.Errorf("the calls %v of %q cannot be told from %q", calls, target, stopped.other)
	}
	// A token gives leave for some others that are named, and an open call needs none. No policy
	// is about either.
	others := slices.ContainsFunc(a.Copies[0].Document.Calls, func(c openapi.Call) bool {
		return c.Auth.Check != openapi.AuthIAM && slices.Contains(calls, c.OperationID)
	})
	if len(may.allow) == 0 && !others {
		return nil, fmt.Errorf("none of the calls %v is one of %q", calls, target)
	}
	statement := func(effect string, on []string) offer.Effect {
		var resources []offer.Value
		for _, r := range on {
			resources = append(resources, offer.RefTo(OutputARN, "/"+stage+"/"+r))
		}
		return offer.Policy(effect, []string{"execute-api:Invoke"}, resources)
	}
	var effects []offer.Effect
	if len(may.allow) > 0 {
		effects = append(effects, statement("Allow", may.allow))
	}
	if len(may.deny) > 0 {
		effects = append(effects, statement("Deny", may.deny))
	}
	if offer.Has(consumer, offer.KeyValue) {
		effects = append(effects, offer.Pair(ValueURL, offer.RefTo(a.addressFor(consumer), ""), offer.AtMost(a.MaxURL)))
	}
	return effects, nil
}

// addressFor is the output with the address that what connects gets. A function may answer this
// API's calls, so it cannot wait for the API's own name, and before that is there its calls would
// fail. So it gets AWS's own address, which always works, and a custom module does too, as a function may
// use what it makes. Tests get the name, so that a deployment shows that it works.
func (a API) addressFor(consumer []offer.Capability) string {
	if a.Theirs || offer.Has(consumer, offer.TestLogin) {
		return OutputURL
	}
	return outputAWSURL
}

// stage is the name of the API's one stage, whose calls have no prefix in their address. An API
// of another project's is one of rdk's, or has such a stage too.
const stage = "$default"
