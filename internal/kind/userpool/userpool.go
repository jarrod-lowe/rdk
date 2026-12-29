// Package userpool is the user-pool resource kind: the people who can log in, and the apps
// that they log in to, as an Amazon Cognito user pool whose security settings no definition
// can change (DD-42). It owns its schema, its Terraform module (embedded below), and its
// definition->module-input mapping.
package userpool

import (
	"embed"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

//go:embed module
var moduleFS embed.FS

// Kind is the user-pool resource kind.
type Kind struct {
	module fs.FS
}

// New returns the user-pool kind with its module subtree rooted for vendoring.
func New() Kind {
	sub, err := fs.Sub(moduleFS, "module")
	if err != nil {
		panic(err) // unreachable: "module" is a valid path and //go:embed guarantees the subtree at compile time
	}
	return Kind{module: sub}
}

const (
	scopesField     = "scopes" // of the pool, and of a client
	clientsField    = "clients"
	returnField     = "return_to"
	logoutField     = "log_out_to"
	loginDaysField  = "login_days"
	protectionField = "deletion_protection"

	// The defaults are also in the module's variables.tf. A test compares the two.
	defaultLoginDays  = 30
	defaultProtection = true
)

// Cognito takes a refresh token's time from an hour to ten years, as it counts them. This
// is in days, so it starts at one:
// https://docs.aws.amazon.com/cognito-user-identity-pools/latest/APIReference/API_CreateUserPoolClient.html
var one, tenYears = 1, 3650

// Cognito's limits:
// https://docs.aws.amazon.com/cognito-user-identity-pools/latest/APIReference/API_ResourceServerScopeType.html
// https://docs.aws.amazon.com/cognito-user-identity-pools/latest/APIReference/API_CreateUserPoolClient.html
// https://docs.aws.amazon.com/cognito/latest/developerguide/quotas.html
const (
	maxScopes           = 100
	maxScopeDescription = 256
	// maxScopeName leaves room for the project's name and a slash in the 256 characters
	// that a client's scope can have. A project's name is at most 59 characters, as the
	// login address has 63 for it, an environment, a pool and two dashes.
	maxScopeName    = 196
	maxClientScopes = 49 // and openid
	maxClientName   = 128
	// maxClients is how many looks one pool can have, and each client needs one for its
	// login pages to work.
	maxClients = 20
)

// Name is the kind's name as written in a definition file's `kind:` field.
func (Kind) Name() string { return "user-pool" }

// Policies lists the kinds of policy that a pool accepts.
func (Kind) Policies() []string { return []string{"policy/user-pool"} }

// Schema returns the user-pool kind's field metadata.
func (Kind) Schema() schema.Kind {
	address := &schema.Field{Type: schema.StringType, MaxLen: maxAddress, Description: "One address.", Example: "https://app.example.com/callback"}
	return schema.Kind{
		Name:        "user-pool",
		Description: "The people who can log in, and the apps that they log in to, as an Amazon Cognito user pool.",
		Validate:    validate,
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Resource name; the naming policy builds the pool's name in AWS and its login address from it, and it is the Terraform module label always. " +
					"Passkeys belong to the login address, so choose it before anyone adds one.",
				Example: "people"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "Who the pool is for. It is also the pool's Purpose tag, where a character that Cognito does not take in a tag, such as a comma, is a space, and the end is cut at 256 characters.",
				Example:     "Everyone who can use the app"},
			{Name: scopesField, Type: schema.MapType, Required: true,
				KeyPattern: `^[A-Za-z0-9][A-Za-z0-9._:-]*$`, KeyPatternHint: "letters, digits and . _ : - only, starting with a letter or a digit",
				Description: "What a token can be for: a name for each, and what it allows. In a token the name is <project>/<scope>, such as demo/api, the same in every environment. At least one.",
				Example:     "{ api: Read and change your own notes }",
				Item:        &schema.Field{Type: schema.StringType, Required: true, MaxLen: maxScopeDescription, Description: "What the scope allows.", Example: "Read and change your own notes"}},
			{Name: clientsField, Type: schema.MapType, Required: true,
				Description: "The apps that people log in to, by a name for each. None has a secret. At least one.",
				Example:     "{ web: { description: The web app, return_to: [https://app.example.com/callback], log_out_to: [https://app.example.com/] } }",
				Item: &schema.Field{Type: schema.ObjectType, Description: "One app.",
					Example: "{ description: The web app, return_to: [https://app.example.com/callback], log_out_to: [https://app.example.com/] }",
					Fields: []schema.Field{
						{Name: "description", Type: schema.StringType, Required: true, Description: "What the app is.", Example: "The web app"},
						{Name: returnField, Type: schema.ListType, Required: true, ByType: true, Unique: true, NotEmpty: true, MaxItems: maxAddresses, Item: address,
							Description: "Where the login page may send people back to: https addresses, or http ones on the person's own computer. One list, or a list for each type of environment. " +
								"The page for adding a passkey goes back to the first.",
							Example: "[https://app.example.com/callback]"},
						{Name: logoutField, Type: schema.ListType, Required: true, ByType: true, Unique: true, NotEmpty: true, MaxItems: maxAddresses, Item: address,
							Description: "Where people may go after they log out: as for return_to, one list, or a list for each type of environment. " +
								"Every app has to log out of the login page as soon as it has its tokens.",
							Example: "[https://app.example.com/]"},
						{Name: scopesField, Type: schema.ListType, Unique: true, NotEmpty: true, MaxItems: maxClientScopes,
							Item:        &schema.Field{Type: schema.StringType, Description: "The name of one of the pool's scopes.", Example: "api"},
							Description: "The scopes that this app can ask for, by their names in the pool. All of them if it is left out.",
							Example:     "[api]"},
					}}},
			{Name: loginDaysField, Type: schema.IntType, Min: &one, Max: &tenYears, RdkDefault: defaultLoginDays,
				Description: "How many days someone stays logged in. It counts from the login, and using the app does not extend it. Default 30. Another number is for logins from then on.",
				Example:     "30"},
			{Name: protectionField, Type: schema.BoolType, RdkDefault: defaultProtection,
				Description: "Whether AWS refuses to delete the pool. Default true. To delete a pool, set this to false and deploy, and then remove the definition and deploy again. All users go with it.",
				Example:     "false"},
		},
	}
}

func refuse(code, field, summary, hint string) *schema.FieldError {
	return &schema.FieldError{Code: code, Field: field, Summary: summary, Hint: hint}
}

// validate is the kind's schema.Kind.Validate hook: what Cognito would refuse, and what
// only the whole definition shows.
func validate(attrs map[string]any) *schema.FieldError {
	scopes, _ := attrs[scopesField].(map[string]any)
	clients, _ := attrs[clientsField].(map[string]any)
	for _, f := range []struct {
		field, one string
		is, limit  int
		example    string
	}{
		{scopesField, "scope", len(scopes), maxScopes, "api: Read and change your own notes"},
		{clientsField, "client", len(clients), maxClients, "web, with a description, return_to and log_out_to"},
	} {
		switch {
		case f.is == 0:
			return refuse(diag.CodeEmptyField, f.field, fmt.Sprintf("field %q is empty, and a pool needs at least one %s", f.field, f.one), "add one, such as "+f.example)
		case f.is > f.limit:
			return refuse(diag.CodeListTooLong, f.field, fmt.Sprintf("field %q has %d items; the limit is %d", f.field, f.is, f.limit), "remove some, or make a second pool")
		}
	}
	names := slices.Sorted(maps.Keys(scopes))
	for _, name := range names {
		if fe := tooLong(schema.SettingName(scopesField, name), "scope", name, maxScopeName); fe != nil {
			return fe
		}
	}
	for _, name := range slices.Sorted(maps.Keys(clients)) {
		client, _ := clients[name].(map[string]any)
		if fe := validateClient(name, client, names); fe != nil {
			return fe
		}
	}
	return nil
}

func tooLong(field, what, name string, limit int) *schema.FieldError {
	if n := utf8.RuneCountInString(name); n > limit {
		return refuse(diag.CodeStringTooLong, field, fmt.Sprintf("the name of the %s is %d characters long; the limit is %d", what, n, limit), "shorten it")
	}
	return nil
}

func validateClient(name string, client map[string]any, scopes []string) *schema.FieldError {
	at := schema.SettingName(clientsField, name)
	if fe := tooLong(at, "client", name, maxClientName); fe != nil {
		return fe
	}
	asks, given := client[scopesField].([]string)
	for i, scope := range asks {
		if !slices.Contains(scopes, scope) {
			return refuse(diag.CodePoolScopeUnknown, fmt.Sprintf("%s.%s[%d]", at, scopesField, i),
				fmt.Sprintf("the pool has no scope %q", scope), "the scopes are "+strings.Join(scopes, ", ")+". Add it to the pool's scopes, or correct the name")
		}
	}
	if !given && len(scopes) > maxClientScopes {
		return refuse(diag.CodeListTooLong, at, fmt.Sprintf("the client can ask for all %d scopes of the pool; the limit is %d", len(scopes), maxClientScopes),
			"list the ones that it needs in "+scopesField)
	}
	for _, field := range []string{returnField, logoutField} {
		lists, ok := client[field].(schema.ByType)
		if !ok {
			lists = schema.ByType{"": client[field]}
		}
		for _, typ := range slices.Sorted(maps.Keys(lists)) {
			path := schema.SettingName(at, field)
			if typ != "" {
				path = schema.SettingName(path, typ)
			}
			list, _ := lists[typ].([]string)
			for i, address := range list {
				if why, hint := wrongAddress(address); why != "" {
					return refuse(diag.CodePoolAddress, fmt.Sprintf("%s[%d]", path, i), fmt.Sprintf("the address %q %s", address, why), hint)
				}
			}
		}
	}
	return nil
}

// ModuleFS returns the embedded HCL module, rooted at its top-level files.
func (k Kind) ModuleFS() fs.FS { return k.module }

// ModuleCall maps definition attrs to module inputs. A list of addresses that differs
// between environments is a reference by now (schema.Field.ByType). The module has rdk's
// own values for what nobody says.
func (Kind) ModuleCall(attrs map[string]any) (map[string]any, error) {
	scopes, _ := attrs[scopesField].(map[string]any)
	defined, _ := attrs[clientsField].(map[string]any)
	clients := make(map[string]any, len(defined))
	for name, v := range defined {
		client, ok := v.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("user-pool: the client %q is no mapping", name)
		}
		asks := scopesOf(client, scopes)
		for _, field := range []string{returnField, logoutField} {
			if _, byType := client[field].(schema.ByType); byType {
				return nil, fmt.Errorf("user-pool: the client %q has %s by type of environment, and rdk has not chosen", name, field)
			}
		}
		clients[name] = map[string]any{returnField: client[returnField], logoutField: client[logoutField], scopesField: asks}
	}
	inputs := map[string]any{"description": attrs["description"], scopesField: maps.Clone(scopes), clientsField: clients}
	for _, name := range []string{loginDaysField, protectionField} {
		if v, ok := attrs[name]; ok { // left to the module if nobody says
			inputs[name] = v
		}
	}
	return inputs, nil
}

// scopesOf is the scopes that a client can ask for, sorted: its own, or all of the pool's.
func scopesOf(client, scopes map[string]any) []string {
	if asks, given := client[scopesField].([]string); given {
		return slices.Sorted(slices.Values(asks))
	}
	return slices.Sorted(maps.Keys(scopes))
}

// TokenScopes is the pool's scopes. InToken is what the module's output scopes has.
func (Kind) TokenScopes(attrs map[string]any, project string) []schema.TokenScope {
	scopes, _ := attrs[scopesField].(map[string]any)
	clients, _ := attrs[clientsField].(map[string]any)
	var out []schema.TokenScope
	for _, name := range slices.Sorted(maps.Keys(scopes)) {
		s := schema.TokenScope{Name: name, InToken: project + "/" + name}
		for _, app := range slices.Sorted(maps.Keys(clients)) {
			if client, _ := clients[app].(map[string]any); slices.Contains(scopesOf(client, scopes), name) {
				s.Clients = append(s.Clients, app)
			}
		}
		out = append(out, s)
	}
	return out
}

// UsesProject marks the module as one that has the project's name in what it makes: the
// scopes in a token.
func (Kind) UsesProject() {}

// NameInputs lists the inputs NameNeeds fills.
func (Kind) NameInputs() []string { return []string{"name"} }

// maxDomain is the longest first part of a login address, which is shorter than what
// Cognito takes as the name of a pool:
// https://docs.aws.amazon.com/cognito-user-identity-pools/latest/APIReference/API_CreateUserPoolDomain.html
const maxDomain = 63

// NameNeeds is the pool's name, which is also the first part of its login address. That is
// shared with every other customer of AWS in the Region, so it only has to differ from
// rdk's own names in the Region, in any account. AWS says if someone else has it.
func (Kind) NameNeeds(_ map[string]any, env naming.Environment) ([]naming.Need, error) {
	ns, err := naming.AWS("cognito-domain", env.Region)
	if err != nil {
		return nil, err
	}
	return []naming.Need{{
		Input: "name", Label: "user pool and login address", Namespace: ns,
		Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: maxDomain,
			// https://docs.aws.amazon.com/cognito/latest/developerguide/cognito-user-pools-assign-domain-prefix.html
			Words: []string{"aws", "amazon", "cognito"}},
	}}, nil
}

// Outputs lists what other definitions may refer to. None is secret, or gives any access.
func (Kind) Outputs(map[string]any) []string {
	return []string{"client_ids", "issuer", "login_url", "logout_addresses", "passkey_addresses", "scopes"}
}

// Publishable is what an app of another project needs to log people in, and to check their
// tokens (DD-43). The ID of a client is no secret. The pool's own ID and ARN are not here, as
// they are for managing it, and its scopes are not addresses.
func (Kind) Publishable(attrs map[string]any) offer.Publishable {
	values := []offer.PublishableValue{{Name: "issuer", Output: "issuer"}, {Name: "login-url", Output: "login_url"}}
	clients, _ := attrs[clientsField].(map[string]any)
	for _, name := range slices.Sorted(maps.Keys(clients)) {
		values = append(values, offer.PublishableValue{Name: name + "-client-id", Output: "client_ids", Key: name})
	}
	return offer.Publishable{Values: values}
}

// Catalogue is the README's list of pools.
func (Kind) Catalogue() (title, item, text string) {
	return "User pools", "user pool", "People log in on Amazon Cognito's own pages, with their email address and a passkey, or a password and\n" +
		"a code from an authenticator app. Only an administrator can add someone, or let in someone who lost\n" +
		"their password. An access token is good for 15 minutes. No app has a secret.\n" +
		"\n" +
		"**Each app has to log out of the login page as soon as it has its tokens.** The page for adding a\n" +
		"passkey reuses a login in the browser. Whoever uses that browser next could add a passkey of their\n" +
		"own, and get in later from anywhere."
}

// CatalogueItem is what the README says of one pool.
func (Kind) CatalogueItem(attrs map[string]any) []schema.Fact {
	var facts []schema.Fact
	scopes, _ := attrs[scopesField].(map[string]any)
	for _, name := range slices.Sorted(maps.Keys(scopes)) {
		facts = append(facts, schema.Fact{Name: "Scope `" + name + "`", Value: fmt.Sprint(scopes[name])})
	}
	clients, _ := attrs[clientsField].(map[string]any)
	for _, name := range slices.Sorted(maps.Keys(clients)) {
		client, _ := clients[name].(map[string]any)
		facts = append(facts, schema.Fact{Name: "Client `" + name + "`", Value: fmt.Sprint(client["description"])})
		for _, f := range []struct{ field, says string }{{returnField, "goes back to"}, {logoutField, "after logging out, goes to"}} {
			facts = append(facts, addresses("Client `"+name+"` "+f.says, client[f.field])...)
		}
	}
	return facts
}

func addresses(says string, v any) []schema.Fact {
	byType, ok := v.(schema.ByType)
	if !ok {
		list, _ := v.([]string)
		return []schema.Fact{{Name: says, Value: strings.Join(list, ", "), Code: true}}
	}
	var facts []schema.Fact
	for _, typ := range slices.Sorted(maps.Keys(byType)) {
		where := "in environments of the type " + typ
		if typ == schema.DefaultType {
			where = "in environments of any other type"
			if len(byType) == 1 {
				where = "in every environment"
			}
		}
		list, _ := byType[typ].([]string)
		facts = append(facts, schema.Fact{Name: says + ", " + where, Value: strings.Join(list, ", "), Code: true})
	}
	return facts
}
