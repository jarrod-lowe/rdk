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
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind/config"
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
	testsField      = "test_logins"
	projectsField   = "used_by_projects"  // of a test login
	AllowField      = "allow_test_logins" // only in a policy
	LoginSetting    = "test_login"        // of a connection
	appsSetting     = "apps"              // the same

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
	// maxTestLogins keeps a pool well below the clients that it can have.
	maxTestLogins      = 20
	maxTestLoginScopes = 50 // a client's limit: there is no openid here
	MaxTestLoginName   = maxClientName - len(testClientPrefix)
	defaultAllowed     = true
	defaultAllowedProd = false
	maxTag             = 256               // IAM's and Cognito's limit for the value of a tag
	testClientPrefix   = "rdk-test-login-" // the pipeline finds the clients by it: replace-secrets.sh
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
		Data:        schema.HandlesData,
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Resource name; the naming policy builds the pool's name in AWS and its login address from it, and it is the Terraform module label always. " +
					"Passkeys belong to the login address, so choose it before anyone adds one. A connection to a dns-zone gives the pool a domain name for that.",
				Example: "people"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "Who the pool is for. It is also the pool's Purpose tag, where a character that Cognito does not take in a tag, such as a comma, is a space, and the end is cut at 256 characters.",
				Example:     "Everyone who can use the app"},
			schema.DataClassificationField(),
			{Name: scopesField, Type: schema.MapType, LessSafe: schema.NoneLessSafe, Required: true,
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
						{Name: returnField, Type: schema.ListType, LessSafe: schema.NoneLessSafe, Required: true, ByType: true, Unique: true, NotEmpty: true, MaxItems: maxAddresses, Item: address,
							Description: "Where the login page may send people back to: https addresses, or http ones on the person's own computer. One list, or a list for each type of environment. " +
								"The page for adding a passkey goes back to the first.",
							Example: "[https://app.example.com/callback]"},
						{Name: logoutField, Type: schema.ListType, LessSafe: schema.NoneLessSafe, Required: true, ByType: true, Unique: true, NotEmpty: true, MaxItems: maxAddresses, Item: address,
							Description: "Where people may go after they log out: as for return_to, one list, or a list for each type of environment. " +
								"Every app has to log out of the login page as soon as it has its tokens.",
							Example: "[https://app.example.com/]"},
						{Name: scopesField, Type: schema.ListType, LessSafe: schema.NoneLessSafe, Unique: true, NotEmpty: true, MaxItems: maxClientScopes,
							Item:        &schema.Field{Type: schema.StringType, Description: "The name of one of the pool's scopes.", Example: "api"},
							Description: "The scopes that this app can ask for, by their names in the pool. All of them if it is left out.",
							Example:     "[api]"},
					}}},
			{Name: testsField, Type: schema.MapType,
				Description: "Logins for tests, by a name for each: no person is there, so an app logs in as itself. Only a definition of the kind deploy-tests, scheduled-tests or browser-tests can use one, with a connection. " +
					"No secret that works is kept between two runs. " +
					"In environments of the type prod there is none, unless a policy says so with allow_test_logins.",
				Example: "{ tester: { description: The tests after a deployment, scopes: [api] } }",
				Item: &schema.Field{Type: schema.ObjectType, Description: "One login.",
					Example: "{ description: The tests after a deployment, scopes: [api] }",
					Fields: []schema.Field{
						{Name: "description", Type: schema.StringType, Required: true, Description: "What the login is for.", Example: "The tests after a deployment"},
						{Name: scopesField, Type: schema.ListType, LessSafe: schema.NoneLessSafe, Unique: true, NotEmpty: true, MaxItems: maxTestLoginScopes,
							Item:        &schema.Field{Type: schema.StringType, Description: "The name of one of the pool's scopes.", Example: "api"},
							Description: "The scopes that its tokens have, by their names in the pool. All of them if it is left out.",
							Example:     "[api]"},
						{Name: projectsField, Type: schema.ListType, Unique: true, NotEmpty: true,
							Item: &schema.Field{Type: schema.IdentifierType, Link: schema.LinkNone, MaxLen: config.MaxNameLen, Description: "The name of one project, as in its rdk/config.yaml.", Example: "acme-web"},
							Description: "Other projects of rdk's in the same AWS account whose tests in a browser may use this login too, in their environment of the same name. " +
								"A published-addresses has to publish the pool: it then says how to log in. Their tests may make and delete secrets of the pool's apps, as AWS cannot limit that to one app. The apps that people use have none.",
							Example: "[acme-web]"},
					}}},
			{Name: AllowField, Type: schema.BoolType, LessSafe: schema.LessSafeIf("test-logins", true), Needs: testsField, RdkDefault: defaultAllowed, RdkDefaultIn: map[string]any{naming.TypeProd: defaultAllowedProd},
				Description: "Whether the pool has its test logins. Only a policy can say it, so that it is said for a type of environment: a definition's own value would hold in all of them. " +
					"The default policy is true, and false for the type prod. Where it is false the logins are not made, and the tests that need one are skipped.",
				Example: "true"},
			{Name: loginDaysField, Type: schema.IntType, LessSafe: schema.NoneLessSafe, Min: &one, Max: &tenYears, RdkDefault: defaultLoginDays,
				Description: "How many days someone stays logged in. It counts from the login, and using the app does not extend it. Default 30. Another number is for logins from then on.",
				Example:     "30"},
			{Name: protectionField, Type: schema.BoolType, LessSafe: schema.LessSafeIf("deletion-protection-off", false), RdkDefault: defaultProtection,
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
	if fe := validateTestLogins(attrs, names); fe != nil {
		return fe
	}
	if tag := projectsTag(attrs); len(tag) > maxTag {
		return refuse(diag.CodeListTooLong, testsField, fmt.Sprintf("the projects in %s need a tag of the pool with %d characters; the limit is %d", projectsField, len(tag), maxTag),
			"name fewer projects, or make a second pool for some of them")
	}
	return nil
}

// projectsTag is the value of the pool's tag that lets the tests of other projects in. The module
// makes the same. There is a / on both sides of each name, so that none matches a part of another.
func projectsTag(attrs map[string]any) string {
	var all []string
	for _, names := range (Kind{}).ForProjects(attrs) {
		all = append(all, names...)
	}
	slices.Sort(all)
	return "/" + strings.Join(slices.Compact(all), "/") + "/"
}

func validateTestLogins(attrs map[string]any, scopes []string) *schema.FieldError {
	if _, given := attrs[AllowField]; given {
		return refuse(diag.CodePoolTestLoginsPolicy, AllowField, fmt.Sprintf("%q is not for a definition, as it would then hold in every environment, production too", AllowField),
			"remove it, and say it in a policy/user-pool: defaults: { "+AllowField+": { default: true, prod: false } }")
	}
	v, given := attrs[testsField]
	if !given {
		return nil
	}
	logins, _ := v.(map[string]any)
	if len(logins) == 0 {
		return refuse(diag.CodeEmptyField, testsField, fmt.Sprintf("field %q is empty", testsField), "add one, such as tester, with a description, or remove the field")
	}
	if n := len(logins); n > maxTestLogins {
		return refuse(diag.CodeListTooLong, testsField, fmt.Sprintf("field %q has %d items; the limit is %d", testsField, n, maxTestLogins), "remove some")
	}
	for _, name := range slices.Sorted(maps.Keys(logins)) {
		login, _ := logins[name].(map[string]any)
		at := schema.SettingName(testsField, name)
		if fe := tooLong(at, "test login", name, MaxTestLoginName); fe != nil {
			return fe
		}
		if fe := validateScopes(at, "test login", login, scopes, maxTestLoginScopes); fe != nil {
			return fe
		}
	}
	return nil
}

// validateScopes checks the scopes that a client or a test login asks for.
func validateScopes(at, what string, of map[string]any, scopes []string, limit int) *schema.FieldError {
	asks, given := of[scopesField].([]string)
	for i, scope := range asks {
		if !slices.Contains(scopes, scope) {
			return refuse(diag.CodePoolScopeUnknown, fmt.Sprintf("%s.%s[%d]", at, scopesField, i),
				fmt.Sprintf("the pool has no scope %q", scope), "the scopes are "+strings.Join(scopes, ", ")+". Add it to the pool's scopes, or correct the name")
		}
	}
	if !given && len(scopes) > limit {
		return refuse(diag.CodeListTooLong, at, fmt.Sprintf("the %s can ask for all %d scopes of the pool; the limit is %d", what, len(scopes), limit),
			"list the ones that it needs in "+scopesField)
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
	if fe := validateScopes(at, "client", client, scopes, maxClientScopes); fe != nil {
		return fe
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
	if logins, _ := attrs[testsField].(map[string]any); len(logins) > 0 {
		tests := make(map[string]any, len(logins))
		for name, v := range logins {
			login, _ := v.(map[string]any)
			test := map[string]any{scopesField: scopesOf(login, scopes)}
			if projects, _ := login[projectsField].([]string); len(projects) > 0 {
				test[projectsField] = slices.Sorted(slices.Values(projects))
			}
			tests[name] = test
		}
		inputs[testsField] = tests
	}
	for _, name := range []string{AllowField, loginDaysField, protectionField} {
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

// HasTestLogins reports whether a pool with these attributes has a login for tests, in some
// environment.
func (Kind) HasTestLogins(attrs map[string]any) bool {
	logins, _ := attrs[testsField].(map[string]any)
	return len(logins) > 0
}

// ForProjects is the other projects whose tests may use each test login, by its name. A login that
// is for no other is not in it.
func (Kind) ForProjects(attrs map[string]any) map[string][]string {
	logins, _ := attrs[testsField].(map[string]any)
	out := map[string][]string{}
	for name, v := range logins {
		login, _ := v.(map[string]any)
		if projects, _ := login[projectsField].([]string); len(projects) > 0 {
			out[name] = projects
		}
	}
	return out
}

// TestLoginScopes is the scopes that the tokens of a connection's test login have, by their
// names in the pool, sorted. The connection has these settings.
func TestLoginScopes(attrs, settings map[string]any) []string {
	logins, _ := attrs[testsField].(map[string]any)
	login, ok := logins[TestLogin(settings)].(map[string]any)
	if !ok {
		return nil
	}
	scopes, _ := attrs[scopesField].(map[string]any)
	return scopesOf(login, scopes)
}

// TestLogin is the name of the test login that a connection with these settings is to.
func TestLogin(settings map[string]any) string {
	name, _ := settings[LoginSetting].(string)
	return name
}

// Offer describes what a connection to a pool gives: what its apps need to log people in, or one of
// its logins for tests. Which of the two depends on what connects: see CheckConnection.
func (Kind) Offer() offer.Offer {
	return offer.Offer{
		Description: "What an app needs to log people in: the issuer, the address of the login pages, and the ID and the scopes of each app that is named. None of it is secret, and it gives no leave to do anything. " +
			"Or, for deploy-tests, scheduled-tests and browser-tests only, a login for tests, to make the calls of an API that need one. No secret is kept: each run of the tests makes one, gets a token with it, and deletes it.",
		Requires: []offer.Capability{offer.KeyValue},
		Several:  true,
		Settings: []schema.Field{
			{Name: appsSetting, Type: schema.ListType, LessSafe: schema.NoneLessSafe, Unique: true, NotEmpty: true,
				Description: "The apps to get the details of, by their names in the pool's clients. Needed by everything but tests, which cannot have it.",
				Example:     "[web, cli]",
				Item:        &schema.Field{Type: schema.StringType, Description: "The name of one app.", Example: "web"}},
			{Name: LoginSetting, Type: schema.StringType, LessSafe: schema.NoneLessSafe,
				Description: "The login, by its name in the pool's test_logins. Needed by deploy-tests, scheduled-tests and browser-tests, and nothing else can have it.", Example: "tester"},
		},
	}
}

// Edge says what a connection means.
func (Kind) Edge(_, settings map[string]any) offer.Edge {
	if TestLogin(settings) == "" {
		return offer.Edge{Type: "apps", Description: "gets what apps need to log people in to", Data: offer.DataToConsumer, Carries: offer.CarriesNoData}
	}
	return offer.Edge{Type: "test-login", Description: "logs in, for tests, to", Data: offer.DataToConsumer, Carries: offer.CarriesAnswers}
}

// CheckConnection refuses a test login or an app that the pool does not have, and holds each
// consumer to its own setting: tests name a test login, and everything else names apps. So there
// is always exactly one of the two.
func (Kind) CheckConnection(target string, attrs, settings map[string]any, consumer []offer.Capability) *schema.FieldError {
	if !offer.Has(consumer, offer.TestLogin) {
		return checkApps(target, attrs, settings)
	}
	logins, _ := attrs[testsField].(map[string]any)
	if _, given := settings[appsSetting]; given {
		return refuse(diag.CodeConnectionAppsRefused, appsSetting, "is not for tests, as no person is there to log in to an app",
			"name one of the pool's "+testsField+" instead, such as "+LoginSetting+": "+exampleOf(logins, "tester"))
	}
	if _, given := settings[LoginSetting]; !given {
		return refuse(diag.CodeMissingField, LoginSetting, "is missing, and tests need it to log in",
			"name one of the pool's "+testsField+", such as "+LoginSetting+": "+exampleOf(logins, "tester"))
	}
	name := TestLogin(settings)
	if _, ok := logins[name]; ok {
		return nil
	}
	hint := "the test logins of " + target + " are " + strings.Join(slices.Sorted(maps.Keys(logins)), ", ")
	if len(logins) == 0 {
		hint = "add it to " + target + ": " + testsField + ": { " + name + ": { description: The tests after a deployment } }"
	}
	return refuse(diag.CodeConnectionTestLoginUnknown, LoginSetting, fmt.Sprintf("is %q, and %q has no test login of that name", name, target), hint)
}

// exampleOf is the first of names, or another if there is none.
func exampleOf(names map[string]any, other string) string {
	if len(names) == 0 {
		return other
	}
	return slices.Min(slices.Collect(maps.Keys(names)))
}

func checkApps(target string, attrs, settings map[string]any) *schema.FieldError {
	clients, _ := attrs[clientsField].(map[string]any)
	names := strings.Join(slices.Sorted(maps.Keys(clients)), ", ")
	if _, given := settings[LoginSetting]; given {
		return refuse(diag.CodeConnectionCapabilityMissing, LoginSetting, "is for tests, and only a definition of the kind deploy-tests, scheduled-tests or browser-tests can log in with it",
			"to get the details of the pool's apps, name them instead, as in "+appsSetting+": ["+names+"], or remove the connection")
	}
	apps, given := settings[appsSetting].([]string)
	if !given {
		return refuse(diag.CodeMissingField, appsSetting, "is missing, so nothing says which apps' details to give", "the apps of "+target+" are "+names+": name one or more")
	}
	for i, app := range apps {
		if _, ok := clients[app]; !ok {
			return refuse(diag.CodeConnectionAppUnknown, fmt.Sprintf("%s[%d]", appsSetting, i), fmt.Sprintf("is %q, and %q has no app of that name", app, target),
				"the apps of "+target+" are "+names)
		}
	}
	return nil
}

// LoginValue is the name of the value with what a test needs to log in with a test login.
func LoginValue(name string) string { return "test_login_" + strings.ReplaceAll(name, "-", "_") }

// maxTestLoginValue is well over the pool's ID, the client's and the login address, in JSON.
const maxTestLoginValue = 400

// SecretActions are what the tests may do in the pool: make a secret for a client that has
// secrets, and delete it. No action here shows the value of a secret that is there already.
var SecretActions = []string{"cognito-idp:AddUserPoolClientSecret", "cognito-idp:DeleteUserPoolClientSecret", "cognito-idp:ListUserPoolClientSecrets"}

// Effects is what a connection gives. AWS cannot hold these actions to one client. The
// people's clients have no secret, and Cognito gives none to a client that was made without.
func (Kind) Effects(_ string, attrs, settings map[string]any, names []string, _ []offer.Capability) ([]offer.Effect, error) {
	name := TestLogin(settings)
	if name == "" {
		return appEffects(attrs, settings, names), nil
	}
	return LoginEffects(settings, func(login string) (arn, how offer.Value) {
		return offer.RefTo("test_logins_arn", ""), offer.RefToEntry("test_logins", login)
	}), nil
}

// LoginEffects is what a connection to a test login gives, wherever its pool is: leave for the
// secrets of the pool, and how to log in. of says where the target has the two for a login.
func LoginEffects(settings map[string]any, of func(login string) (arn, how offer.Value)) []offer.Effect {
	name := TestLogin(settings)
	arn, how := of(name)
	return []offer.Effect{
		offer.Policy("Allow", SecretActions, []offer.Value{arn}),
		offer.Pair(LoginValue(name), how, offer.AtMost(maxTestLoginValue)),
	}
}

const (
	// maxPoolID and maxClientID are the most characters that Cognito gives them:
	// https://docs.aws.amazon.com/cognito-user-identity-pools/latest/APIReference/API_UserPoolClientType.html
	maxPoolID   = 55
	maxClientID = 128
)

// appEffects gives what an app needs to log people in, and no permission. The name of an app is a
// resource's, in small letters, digits and dashes. So no two make one key, each key ends in what no
// other value of the pool does, and a function can have every one as a variable.
func appEffects(attrs, settings map[string]any, names []string) []offer.Effect {
	clients, _ := attrs[clientsField].(map[string]any)
	scopes, _ := attrs[scopesField].(map[string]any)
	effects := []offer.Effect{
		offer.Pair("issuer", offer.RefTo("issuer", ""), offer.Between(len("https://issuer-cognito-idp..amazonaws.com/us-east-1us-east-1_"), len("https://issuer-cognito-idp..amazonaws.com/")+naming.MaxRegionLength+maxPoolID)),
		offer.Pair("login_url", offer.RefTo("login_url", ""), loginURLLength(names)),
	}
	apps, _ := settings[appsSetting].([]string)
	for _, app := range apps {
		client, _ := clients[app].(map[string]any)
		asks := scopesOf(client, scopes)
		length := len("openid")
		for _, scope := range asks {
			length += len(" /" + scope)
		}
		key := strings.ReplaceAll(app, "-", "_")
		effects = append(effects,
			offer.Pair(key+"_client_id", offer.RefToEntry("client_ids", app), offer.Between(1, maxClientID)),
			offer.Pair(key+"_scopes", offer.RefToEntry("client_scopes", app), offer.Exactly(length).PlusProject(len(asks))))
	}
	return effects
}

// loginURLLength is the length of the address of the login pages, in bytes. An empty name, or
// none, is an environment where the name is not known. The pool may have a domain name of its own
// in some environments (DD-55), which is not known here, so its bounds count in all of them.
func loginURLLength(names []string) offer.Length {
	const (
		around  = len("https://.auth..amazoncognito.com")
		ownLess = len("https://a.b.c")
		ownMost = len("https://") + maxLoginName
	)
	if len(names) == 0 || slices.Contains(names, "") {
		return offer.AtLeast(ownLess)
	}
	most := ownMost
	for _, n := range names {
		most = max(most, around+naming.MaxRegionLength+len(n))
	}
	return offer.Between(ownLess, most)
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

// Capabilities lists what a pool can receive: a domain name for its login pages (DD-55).
func (Kind) Capabilities() []offer.Capability { return []offer.Capability{offer.DomainName} }

// maxLoginName is the longest name that Cognito takes for its login pages:
// https://docs.aws.amazon.com/cognito-user-identity-pools/latest/APIReference/API_CreateUserPoolDomain.html
const maxLoginName = 63

// DomainUse is what the name has to be. Cognito wants its certificate in us-east-1, which only one
// partition has. It also wants an A record for the name above:
// https://docs.aws.amazon.com/cognito/latest/developerguide/cognito-user-pools-add-custom-domain.html
func (Kind) DomainUse() offer.DomainUse {
	return offer.DomainUse{What: "a login name", MaxLength: maxLoginName, Partition: "aws", AddressAbove: true}
}

// CheckLinks refuses a second name: a pool has one of its own.
func (Kind) CheckLinks(links []emit.Connected) *schema.FieldError {
	if len(links) < 2 {
		return nil
	}
	return refuse(diag.CodeConnectionMultiple, "connections."+links[1].Target,
		fmt.Sprintf("the pool asks for names in %q and in %q, and its login pages have one name", links[0].Target, links[1].Target),
		"keep one: passkeys belong to one name, so a second would be of no use for them")
}

// CheckReceived finds nothing wrong: the deployment file has the names, and is checked by itself.
func (Kind) CheckReceived(map[string]any, []offer.Rendered, []naming.Environment) []schema.FieldError {
	return nil
}

// DeliveredKey changes nothing: a pool gets no key-value data.
func (Kind) DeliveredKey(_, key string) string { return key }

// CheckKey takes every key: see DeliveredKey.
func (Kind) CheckKey(string) error { return nil }

// ConnectionInputs is the name for the login pages.
func (Kind) ConnectionInputs(effects []offer.Rendered) (map[string]any, error) {
	inputs := map[string]any{}
	for _, r := range effects {
		d, ok := r.Domain()
		if !ok || len(inputs) > 0 {
			return nil, fmt.Errorf("user-pool: %q gives something other than one domain name", r.Source())
		}
		inputs["domain_name"], inputs["domain_proved"], inputs["domain_after"] = d.Name, d.Proof, d.Sites
	}
	return inputs, nil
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
func (k Kind) Outputs(attrs map[string]any) []string {
	out := []string{"client_ids", "issuer", "login_url", "logout_addresses", "passkey_addresses"}
	if len(k.ForProjects(attrs)) > 0 {
		out = append(out, forProjectsOutput)
	}
	return append(out, "scopes")
}

// forProjectsOutput has the test logins that other projects may use, by name.
const forProjectsOutput = "project_test_logins"

// PublishedLogin is the name of the value that says how to log in with a test login, which another
// project reads.
func PublishedLogin(name string) string { return name + "-test-login" }

// Publishable is what an app of another project needs to log people in, and to check their
// tokens (DD-43). The ID of a client is no secret. The pool's own ID and ARN are not here, as
// they are for managing it, and its scopes are not addresses. A test login is here only if it is for
// other projects too. Its value has the pool's ID as well, which their tests need, and no secret.
func (k Kind) Publishable(attrs map[string]any) offer.Publishable {
	values := []offer.PublishableValue{{Name: "issuer", Output: "issuer"}, {Name: "login-url", Output: "login_url"}}
	clients, _ := attrs[clientsField].(map[string]any)
	for _, name := range slices.Sorted(maps.Keys(clients)) {
		values = append(values, offer.PublishableValue{Name: name + "-client-id", Output: "client_ids", Key: name})
	}
	for _, name := range slices.Sorted(maps.Keys(k.ForProjects(attrs))) {
		values = append(values, offer.PublishableValue{Name: PublishedLogin(name), Output: forProjectsOutput, Key: name})
	}
	return offer.Publishable{Values: values}
}

// Catalogue is the README's list of pools.
func (Kind) Catalogue() (title, item, text string) {
	return "User pools", "user pool", "People log in on Amazon Cognito's own pages, with their email address and a passkey, or a password and\n" +
		"a code from an authenticator app. Only an administrator can add someone, or let in someone who lost\n" +
		"their password. An access token is good for 15 minutes. No app that people use has a secret.\n" +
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
	logins, _ := attrs[testsField].(map[string]any)
	for _, name := range slices.Sorted(maps.Keys(logins)) {
		login, _ := logins[name].(map[string]any)
		facts = append(facts, schema.Fact{Name: "Test login `" + name + "`", Value: fmt.Sprint(login["description"])},
			schema.Fact{Name: "Test login `" + name + "` has the scopes", Value: strings.Join(scopesOf(login, scopes), ", "), Code: true})
		if projects, _ := login[projectsField].([]string); len(projects) > 0 {
			facts = append(facts, schema.Fact{Name: "Test login `" + name + "` is also for the projects", Value: strings.Join(slices.Sorted(slices.Values(projects)), ", "), Code: true})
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

// DataHandled says that the people are in the environment's Region. What AWS does elsewhere for the login pages and for email
// is in the generated README, as there is no choice.
func (Kind) DataHandled(map[string]any, schema.DataIn) schema.DataHandled {
	return schema.DataHandled{Places: []schema.DataPlace{{}}, OldestTLS: schema.TLS12, AtRest: schema.AtRestOnlyAWSKey}
}
