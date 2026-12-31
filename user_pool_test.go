package main

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/kind/userpool"
)

// userPoolTest is one test of the user-pool module.
func userPoolTest(command, variables, checks string) string {
	return `
mock_provider "aws" {
  mock_data "aws_region" {
    defaults = { region = "ap-southeast-2" }
  }
  mock_data "aws_partition" {
    defaults = { partition = "aws" }
  }
  mock_data "aws_caller_identity" {
    defaults = { account_id = "123456789012" }
  }
  mock_data "aws_default_tags" {
    defaults = { tags = { "a:project" = "demo" } }
  }
  mock_data "aws_cognito_user_pools" {
    defaults = { ids = [] }
  }
  mock_resource "aws_cloudcontrolapi_resource" {
    defaults = { id = "ap-southeast-2_ours" }
  }
  mock_resource "aws_cognito_user_pool_client" {
    defaults = { id = "abc123" }
  }
}

run "pool" {
  command = ` + command + `
  variables {
    name    = "demo-dev-people"
    project = "demo"
    scopes  = { api = "Read your notes", admin = "Close an account" }
    clients = {
      web = { return_to = ["https://app.example.com/a?b=c", "http://localhost:1/"], log_out_to = ["https://app.example.com/"], scopes = ["api"] }
    }
    ` + variables + `
  }
` + checks + `
}
`
}

// What the README and the design promise of every pool is here once more, on purpose: a
// change of the module that loosens a login has to change this too.
var userPoolModuleTests = map[string]string{
	"always.tftest.hcl": userPoolTest("apply", `description = "Everyone, by invitation"`, `
  assert {
    condition = jsondecode(aws_cloudcontrolapi_resource.pool.desired_state) == {
      UserPoolName                = "demo-dev-people"
      UserPoolTier                = "ESSENTIALS"
      UserPoolTags                = { "a:project" = "demo", Purpose = "Everyone by invitation" }
      DeletionProtection          = "ACTIVE"
      UsernameAttributes          = ["email"]
      UsernameConfiguration       = { CaseSensitive = false }
      AdminCreateUserConfig       = { AllowAdminCreateUserOnly = true }
      AccountRecoverySetting      = { RecoveryMechanisms = [{ Name = "admin_only", Priority = 1 }] }
      MfaConfiguration            = "ON"
      EnabledMfas                 = ["SOFTWARE_TOKEN_MFA"]
      WebAuthnUserVerification    = "required"
      WebAuthnFactorConfiguration = "MULTI_FACTOR_WITH_USER_VERIFICATION"
      Policies = {
        PasswordPolicy = { MinimumLength = 12, RequireLowercase = false, RequireNumbers = false, RequireSymbols = false, RequireUppercase = false }
        SignInPolicy   = { AllowedFirstAuthFactors = ["PASSWORD", "WEB_AUTHN"] }
      }
      IssuerConfiguration = { Type = "UPDATED" }
    }
    error_message = "the pool is not as every pool should be"
  }
  assert {
    condition     = aws_cognito_user_pool_domain.this.domain == "demo-dev-people" && aws_cognito_user_pool_domain.this.managed_login_version == 2
    error_message = "the login address is not the name, with the managed pages"
  }
  assert {
    condition     = aws_cognito_resource_server.this.identifier == "demo" && { for s in aws_cognito_resource_server.this.scope : s.scope_name => s.scope_description } == { api = "Read your notes", admin = "Close an account" }
    error_message = "the scopes are not the project's"
  }
  assert {
    condition = alltrue([for c in [aws_cognito_user_pool_client.this["web"]] :
      c.name == "web" && c.generate_secret == false && c.allowed_oauth_flows_user_pool_client && c.allowed_oauth_flows == toset(["code"]) &&
      c.allowed_oauth_scopes == toset(["openid", "demo/api"]) && c.supported_identity_providers == toset(["COGNITO"]) && c.explicit_auth_flows == toset(["ALLOW_USER_AUTH"]) &&
      c.prevent_user_existence_errors == "ENABLED" && c.enable_token_revocation && c.access_token_validity == 15 && c.id_token_validity == 15 && c.refresh_token_validity == 30 &&
      c.token_validity_units[0].access_token == "minutes" && c.token_validity_units[0].id_token == "minutes" && c.token_validity_units[0].refresh_token == "days" &&
      c.refresh_token_rotation[0].feature == "ENABLED" && c.refresh_token_rotation[0].retry_grace_period_seconds == 60 &&
      c.callback_urls == toset(["https://app.example.com/a?b=c", "http://localhost:1/"]) && c.logout_urls == toset(["https://app.example.com/"])
    ])
    error_message = "the client is not as every client should be"
  }
  assert {
    condition     = aws_cognito_managed_login_branding.this["web"].client_id == "abc123" && aws_cognito_managed_login_branding.this["web"].use_cognito_provided_values
    error_message = "the client has no login pages"
  }
  assert {
    condition = jsondecode(aws_cloudcontrolapi_resource.sessions.desired_state) == {
      UserPoolId = "ap-southeast-2_ours", UserSessionTracking = "ENABLED", TokenSession = { MaxPerUser = 20 }
    }
    error_message = "sessions are not tracked"
  }
  assert {
    condition = jsondecode(aws_cloudcontrolapi_resource.client_sessions["web"].desired_state) == {
      UserPoolId = "ap-southeast-2_ours", ClientId = "abc123", SSOSession = { MaxValidityMinutes = 0 }
    }
    error_message = "a login can use the browser's last one"
  }
  assert {
    condition     = output.issuer == "https://issuer-cognito-idp.ap-southeast-2.amazonaws.com/ap-southeast-2_ours"
    error_message = "the issuer is not the one that AWS describes for the type UPDATED"
  }
  assert {
    condition     = output.login_url == "https://demo-dev-people.auth.ap-southeast-2.amazoncognito.com" && output.scopes == { api = "demo/api", admin = "demo/admin" } && output.client_ids == { web = "abc123" }
    error_message = "the login address, the scopes or the client IDs are wrong"
  }
  assert {
    condition     = output.client_scopes == { web = "openid demo/api" } && toset(split(" ", output.client_scopes["web"])) == aws_cognito_user_pool_client.this["web"].allowed_oauth_scopes
    error_message = "the scopes that an app is told to ask for are not those that it may have"
  }
  assert {
    condition     = output.logout_addresses["web"] == "https://demo-dev-people.auth.ap-southeast-2.amazoncognito.com/logout?client_id=abc123&logout_uri=https%3A%2F%2Fapp.example.com%2F"
    error_message = "the logout address is wrong"
  }
  assert {
    condition     = output.passkey_addresses["web"] == "https://demo-dev-people.auth.ap-southeast-2.amazoncognito.com/passkeys/add?client_id=abc123&redirect_uri=https%3A%2F%2Fapp.example.com%2Fa%3Fb%3Dc"
    error_message = "the page for adding a passkey is wrong"
  }
  assert {
    condition     = length(aws_cognito_user_pool_client.test_login) == 0 && output.test_client_ids == {} && output.test_logins == {} && output.project_test_logins == {} && endswith(output.test_logins_arn, ":userpool/test-logins-are-off")
    error_message = "a pool without test logins has some"
  }
  assert {
    condition     = length(aws_acm_certificate.login) + length(aws_acm_certificate_validation.login) + length(aws_cognito_user_pool_domain.own) == 0 && output.domain_proof == null && output.domain_address == null
    error_message = "a pool without a domain name has parts of one"
  }`),
	"test_logins.tftest.hcl": userPoolTest("apply", `description = "d"
    allow_test_logins = true
    test_logins       = { tester = { scopes = ["api"] } }`, `
  assert {
    condition = alltrue([for c in [aws_cognito_user_pool_client.test_login["tester"]] :
      c.name == "rdk-test-login-tester" && c.generate_secret && c.allowed_oauth_flows_user_pool_client && c.allowed_oauth_flows == toset(["client_credentials"]) &&
      c.allowed_oauth_scopes == toset(["demo/api"]) && c.explicit_auth_flows == toset(["ALLOW_REFRESH_TOKEN_AUTH"]) &&
      c.access_token_validity == 15 && c.token_validity_units[0].access_token == "minutes"
    ])
    error_message = "a test login is not as every one should be"
  }
  assert {
    condition     = output.client_ids == { web = "abc123" } && output.test_client_ids == { tester = "abc123" } && length(aws_cognito_managed_login_branding.this) == 1
    error_message = "a test login is among what people log in to"
  }
  assert {
    condition     = jsondecode(output.test_logins["tester"]) == { pool_id = "ap-southeast-2_ours", client_id = "abc123", login_url = "https://demo-dev-people.auth.ap-southeast-2.amazoncognito.com" }
    error_message = "the tests do not get what they need"
  }
  assert {
    condition     = output.test_logins_arn == "arn:aws:cognito-idp:ap-southeast-2:123456789012:userpool/ap-southeast-2_ours"
    error_message = "the ARN is not the pool's"
  }`),
	"for_projects.tftest.hcl": userPoolTest("apply", `description = "d"
    allow_test_logins = true
    test_logins = {
      tester = { scopes = ["api"] }
      web    = { scopes = ["api"], used_by_projects = ["site", "admin"] }
      more   = { scopes = ["api"], used_by_projects = ["site"] }
    }`, `
  assert {
    condition     = jsondecode(aws_cloudcontrolapi_resource.pool.desired_state).UserPoolTags == { "a:project" = "demo", Purpose = "d", "rdk:test-logins-for" = "/admin/site/" }
    error_message = "the tag does not say whose tests may log in"
  }
  assert {
    condition     = keys(output.project_test_logins) == ["more", "web"] && output.project_test_logins["web"] == output.test_logins["web"] && length(output.project_test_logins["web"]) < 512
    error_message = "other projects do not get the logins that are for them, and no others"
  }`),
	"for_projects_off.tftest.hcl": userPoolTest("apply", `description = "d"
    test_logins = { web = { scopes = ["api"], used_by_projects = ["site"] } }`, `
  assert {
    condition     = jsondecode(aws_cloudcontrolapi_resource.pool.desired_state).UserPoolTags == { "a:project" = "demo", Purpose = "d" } && output.project_test_logins == { web = "off" }
    error_message = "another project's tests can do something where test logins are off, or are not told"
  }`),
	"test_logins_off.tftest.hcl": userPoolTest("apply", `description = "d"
    test_logins = { tester = { scopes = ["api"] } }`, `
  assert {
    condition     = length(aws_cognito_user_pool_client.test_login) == 0 && output.test_client_ids == {}
    error_message = "there is a test login where they are off"
  }
  assert {
    condition     = output.test_logins == { tester = "off" } && output.test_logins_arn == "arn:aws:cognito-idp:ap-southeast-2:123456789012:userpool/test-logins-are-off"
    error_message = "the tests are not told that it is off, or their role can still do something"
  }`),
	"domain.tftest.hcl": strings.Replace(userPoolTest("apply", `description = "Everyone, by invitation"
    domain_name       = "login.example.com"
    domain_proved     = "_abc.login.example.com"
    allow_test_logins = true
    test_logins       = { tester = { scopes = ["api"] } }`, `
  assert {
    condition     = jsondecode(aws_cloudcontrolapi_resource.pool.desired_state).WebAuthnRelyingPartyID == "login.example.com" && length(jsondecode(aws_cloudcontrolapi_resource.pool.desired_state)) == 15
    error_message = "passkeys do not belong to the name, or something else of the pool is another"
  }
  assert {
    condition = alltrue([for c in aws_acm_certificate.login : c.region == "us-east-1" && c.domain_name == "login.example.com" && c.validation_method == "DNS" && c.tags == tomap({ Purpose = "Everyone by invitation" })]) && length(aws_acm_certificate.login) == 1
    error_message = "the certificate is not the one that Cognito needs"
  }
  assert {
    condition     = aws_acm_certificate_validation.login[0].region == "us-east-1" && aws_acm_certificate_validation.login[0].validation_record_fqdns == toset(["_abc.login.example.com"])
    error_message = "nothing waits for the record that proves the certificate"
  }
  assert {
    condition = (aws_cognito_user_pool_domain.own[0].domain == "login.example.com" && aws_cognito_user_pool_domain.own[0].managed_login_version == 2 &&
    aws_cognito_user_pool_domain.own[0].certificate_arn == aws_acm_certificate.login[0].arn && aws_cognito_user_pool_domain.this.domain == "demo-dev-people")
    error_message = "the pool does not have both addresses"
  }
  assert {
    condition = (output.login_url == "https://login.example.com" && startswith(output.logout_addresses["web"], "https://login.example.com/logout?") &&
    startswith(output.passkey_addresses["web"], "https://login.example.com/passkeys/add?") && jsondecode(output.test_logins["tester"]).login_url == "https://login.example.com")
    error_message = "an address is not at the name"
  }
  assert {
    condition     = output.issuer == "https://issuer-cognito-idp.ap-southeast-2.amazonaws.com/ap-southeast-2_ours"
    error_message = "the issuer is another, so every API would refuse the tokens"
  }
  assert {
    condition     = output.domain_proof == { name = "_abc.login.example.com.", type = "CNAME", value = "_def.acm-validations.aws." } && output.domain_address == { target = "d1.cloudfront.net", zone_id = "Z2FDTNDATAQYW2" }
    error_message = "the zone does not get the records to make"
  }`), `  mock_resource "aws_cognito_user_pool_client" {`, `  mock_resource "aws_acm_certificate" {
    defaults = {
      arn                       = "arn:aws:acm:us-east-1:123456789012:certificate/1"
      domain_validation_options = [{ domain_name = "login.example.com", resource_record_name = "_abc.login.example.com.", resource_record_type = "CNAME", resource_record_value = "_def.acm-validations.aws." }]
    }
  }
  mock_resource "aws_cognito_user_pool_domain" {
    defaults = { cloudfront_distribution = "d1.cloudfront.net", cloudfront_distribution_zone_id = "Z2FDTNDATAQYW2" }
  }
  mock_resource "aws_cognito_user_pool_client" {`, 1),
	"settings.tftest.hcl": userPoolTest("plan", `description = "it@example.com's + \"tests\""
    deletion_protection = false
    login_days          = 7`, `
  assert {
    condition     = jsondecode(aws_cloudcontrolapi_resource.pool.desired_state).DeletionProtection == "INACTIVE"
    error_message = "the pool is protected"
  }
  assert {
    condition     = aws_cognito_user_pool_client.this["web"].refresh_token_validity == 7
    error_message = "a login does not last as long as asked"
  }
  assert {
    condition     = jsondecode(aws_cloudcontrolapi_resource.pool.desired_state).UserPoolTags.Purpose == "it@example.com s + tests"
    error_message = "the tag is not the description, in the letters that Cognito takes"
  }`),
	"no_description.tftest.hcl": userPoolTest("plan", `description = "!?!"`, `
  assert {
    condition     = jsondecode(aws_cloudcontrolapi_resource.pool.desired_state).UserPoolTags.Purpose == "demo-dev-people"
    error_message = "with nothing left of the description, the tag is not the name"
  }`),
	"untagged.tftest.hcl": strings.Replace(userPoolTest("plan", `description = "d"`, `
  expect_failures = [aws_cloudcontrolapi_resource.pool]`), `{ "a:project" = "demo" }`, `{}`, 1),
}

func TestUserPoolModule(t *testing.T) {
	t.Parallel()
	testModule(t, userpool.New().ModuleFS(), userPoolModuleTests)
}

// fakePools keeps pools and what is in them in memory, as the Cloud Control API and Cognito
// would. It knows nothing of what Cognito refuses but for what the module's order rests on.
type fakePools struct {
	mu       sync.Mutex
	made     int
	pools    map[string]jsonMap // by ID: the state asked for
	sessions map[string]jsonMap // of a pool, or of a client as pool|client
	domains  map[string]jsonMap
	servers  map[string]jsonMap // by pool
	clients  map[string]jsonMap // by ID
	looks    map[string]jsonMap // by ID
	calls    []string           // each change
	asked    map[string]bool    // each action
	other    []string           // requests it does not know
}

func newFakePools() *fakePools {
	return &fakePools{pools: map[string]jsonMap{}, sessions: map[string]jsonMap{}, domains: map[string]jsonMap{}, servers: map[string]jsonMap{},
		clients: map[string]jsonMap{}, looks: map[string]jsonMap{}, asked: map[string]bool{}}
}

// seen is each change since the last time, and what it did not know.
func (f *fakePools) seen() (calls, other []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	calls, f.calls = f.calls, nil
	return calls, slices.Clone(f.other)
}

// anyType is a schema that takes everything, with a pool's own ID as what names it.
const anyType = `{"typeName":"%s","description":"d","additionalProperties":true,"properties":{"UserPoolId":{"type":"string"},"ClientId":{"type":"string"}},"primaryIdentifier":["/properties/UserPoolId"]}`

func (f *fakePools) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	service, action, _ := strings.Cut(r.Header.Get("X-Amz-Target"), ".")
	body, _ := io.ReadAll(r.Body)
	if action == "" {
		w.Header().Set("Content-Type", "text/xml")
		if !strings.Contains(string(body), "Action=DescribeType") { // STS
			_, _ = w.Write([]byte(`<GetCallerIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><GetCallerIdentityResult>
<Arn>arn:aws:iam::123456789012:user/x</Arn><UserId>x</UserId><Account>123456789012</Account>
</GetCallerIdentityResult></GetCallerIdentityResponse>`))
			return
		}
		f.asked["DescribeType"] = true
		_, _ = fmt.Fprintf(w, `<DescribeTypeResponse xmlns="http://cloudformation.amazonaws.com/doc/2010-05-15/"><DescribeTypeResult><Type>RESOURCE</Type><TypeName>AWS::Cognito::X</TypeName><Schema>%s</Schema></DescribeTypeResult></DescribeTypeResponse>`,
			strings.ReplaceAll(fmt.Sprintf(anyType, "AWS::Cognito::X"), `"`, "&quot;"))
		return
	}
	var in jsonMap
	if err := json.Unmarshal(body, &in); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	call, version := f.cognito, "1.1"
	if service == "CloudApiService" {
		call, version = f.cloudControl, "1.0"
	}
	f.asked[action] = true
	if !strings.HasPrefix(action, "Describe") && !strings.HasPrefix(action, "List") && !strings.HasPrefix(action, "Get") {
		f.calls = append(f.calls, action+" "+string(body))
	}
	out, code := call(action, in)
	w.Header().Set("Content-Type", "application/x-amz-json-"+version)
	if code != "" {
		w.WriteHeader(http.StatusBadRequest)
		out = jsonMap{"__type": code, "message": out["message"]}
	}
	_ = json.NewEncoder(w).Encode(out)
}

func text(v any) string { s, _ := v.(string); return s }

func (f *fakePools) cloudControl(action string, in jsonMap) (jsonMap, string) {
	typ, id := text(in["TypeName"]), text(in["Identifier"])
	in2 := func(of string) map[string]jsonMap {
		if of == "AWS::Cognito::UserPool" {
			return f.pools
		}
		return f.sessions
	}
	done := func(id string) (jsonMap, string) {
		return jsonMap{"ProgressEvent": jsonMap{"Identifier": id, "RequestToken": id, "OperationStatus": "SUCCESS"}}, ""
	}
	switch action {
	case "CreateResource":
		var state jsonMap
		if err := json.Unmarshal([]byte(text(in["DesiredState"])), &state); err != nil {
			return jsonMap{"message": err.Error()}, "InvalidRequestException"
		}
		switch pool := text(state["UserPoolId"]); typ {
		case "AWS::Cognito::UserPool":
			f.made++
			id = fmt.Sprintf("ap-southeast-2_pool%d", f.made)
		case "AWS::Cognito::UserPoolSessionConfigurationAttachment":
			if !slices.ContainsFunc(slices.Collect(maps.Values(f.domains)), func(d jsonMap) bool { return d["UserPoolId"] == pool }) {
				return jsonMap{"message": "the pool has no managed login pages"}, "InvalidRequestException"
			}
			id = pool
		case "AWS::Cognito::UserPoolClientSessionConfigurationAttachment":
			if f.sessions[pool] == nil {
				return jsonMap{"message": "sessions are not tracked"}, "InvalidRequestException"
			}
			id = pool + "|" + text(state["ClientId"])
		default:
			return jsonMap{"message": "not known here"}, "TypeNotFoundException"
		}
		in2(typ)[id] = state
		return done(id)
	case "UpdateResource":
		var patches []jsonMap
		if err := json.Unmarshal([]byte(text(in["PatchDocument"])), &patches); err != nil {
			return jsonMap{"message": err.Error()}, "InvalidRequestException"
		}
		for _, p := range patches {
			at, path := in2(typ)[id], strings.Split(strings.TrimPrefix(text(p["path"]), "/"), "/")
			for _, step := range path[:len(path)-1] {
				at = at[step].(jsonMap)
			}
			if p["op"] == "remove" {
				delete(at, path[len(path)-1])
				continue
			}
			at[path[len(path)-1]] = p["value"]
		}
		return done(id)
	case "DeleteResource":
		if f.pools[id]["DeletionProtection"] == "ACTIVE" && typ == "AWS::Cognito::UserPool" {
			return jsonMap{"message": "The user pool cannot be deleted because deletion protection is activated."}, "InvalidRequestException"
		}
		delete(in2(typ), id)
		return done(id)
	case "GetResourceRequestStatus":
		return done(text(in["RequestToken"]))
	case "GetResource":
		state, ok := in2(typ)[id]
		if !ok {
			return jsonMap{"message": "gone"}, "ResourceNotFoundException"
		}
		b, _ := json.Marshal(state)
		return jsonMap{"TypeName": typ, "ResourceDescription": jsonMap{"Identifier": id, "Properties": string(b)}}, ""
	}
	f.other = append(f.other, action)
	return jsonMap{"message": "not known here"}, "InvalidRequestException"
}

func (f *fakePools) cognito(action string, in jsonMap) (jsonMap, string) {
	pool, client := text(in["UserPoolId"]), text(in["ClientId"])
	gone := func() (jsonMap, string) { return jsonMap{"message": "gone"}, "ResourceNotFoundException" }
	switch action {
	case "ListUserPools":
		out := []any{}
		for _, id := range slices.Sorted(maps.Keys(f.pools)) {
			out = append(out, jsonMap{"Id": id, "Name": f.pools[id]["UserPoolName"]})
		}
		return jsonMap{"UserPools": append(out, jsonMap{"Id": "ap-southeast-2_another", "Name": "demo-dev-people-2"})}, ""
	case "CreateUserPoolDomain":
		in["Status"], in["AWSAccountId"] = "ACTIVE", "123456789012"
		f.domains[text(in["Domain"])] = in
		return jsonMap{}, ""
	case "DescribeUserPoolDomain":
		d := f.domains[text(in["Domain"])]
		if d == nil {
			d = jsonMap{}
		}
		return jsonMap{"DomainDescription": d}, ""
	case "DeleteUserPoolDomain":
		delete(f.domains, text(in["Domain"]))
		return jsonMap{}, ""
	case "CreateResourceServer", "UpdateResourceServer":
		f.servers[pool] = in
		return jsonMap{"ResourceServer": in}, ""
	case "DescribeResourceServer":
		if f.servers[pool] == nil {
			return gone()
		}
		return jsonMap{"ResourceServer": f.servers[pool]}, ""
	case "DeleteResourceServer":
		delete(f.servers, pool)
		return jsonMap{}, ""
	case "CreateUserPoolClient", "UpdateUserPoolClient":
		if client == "" {
			f.made++
			client = fmt.Sprintf("client%d", f.made)
			in["ClientId"] = client
		}
		f.clients[client] = in
		return jsonMap{"UserPoolClient": in}, ""
	case "DescribeUserPoolClient":
		if f.clients[client] == nil {
			return gone()
		}
		return jsonMap{"UserPoolClient": f.clients[client]}, ""
	case "ListUserPoolClients":
		out := []any{}
		for _, id := range slices.Sorted(maps.Keys(f.clients)) {
			out = append(out, jsonMap{"ClientId": id, "UserPoolId": pool, "ClientName": f.clients[id]["ClientName"]})
		}
		return jsonMap{"UserPoolClients": out}, ""
	case "DeleteUserPoolClient":
		delete(f.clients, client)
		return jsonMap{}, ""
	case "CreateManagedLoginBranding":
		f.made++
		look := jsonMap{"ManagedLoginBrandingId": fmt.Sprintf("look%d", f.made), "UserPoolId": pool, "UseCognitoProvidedValues": true, "client": client}
		f.looks[text(look["ManagedLoginBrandingId"])] = look
		return jsonMap{"ManagedLoginBranding": look}, ""
	case "DescribeManagedLoginBranding":
		look := f.looks[text(in["ManagedLoginBrandingId"])]
		if look == nil {
			return gone()
		}
		return jsonMap{"ManagedLoginBranding": look}, ""
	case "DescribeManagedLoginBrandingByClient":
		for _, look := range f.looks {
			if look["client"] == client {
				return jsonMap{"ManagedLoginBranding": look}, ""
			}
		}
		return gone()
	case "DeleteManagedLoginBranding":
		delete(f.looks, text(in["ManagedLoginBrandingId"]))
		return jsonMap{}, ""
	}
	f.other = append(f.other, action)
	return jsonMap{"message": "not known here"}, "InvalidParameterException"
}

// poolProject writes a project with one pool, and gives what runs terraform there.
func poolProject(t *testing.T, url string) (write func(module jsonMap), run func(args ...string) (string, error)) {
	t.Helper()
	tf, dir := terraformBinary(t), t.TempDir()
	if err := os.CopyFS(filepath.Join(dir, "pool"), userpool.New().ModuleFS()); err != nil {
		t.Fatal(err)
	}
	started := false
	write = func(module jsonMap) {
		root := jsonMap{
			"terraform": jsonMap{"required_providers": jsonMap{"aws": jsonMap{"source": "hashicorp/aws", "version": "6.75.0"}}},
			"provider": jsonMap{"aws": jsonMap{"region": "ap-southeast-2", "access_key": "none", "secret_key": "none", "skip_credentials_validation": true, "skip_metadata_api_check": true, "max_retries": 1,
				"default_tags": jsonMap{"tags": jsonMap{"rdk:project": "demo", "rdk:environment": "dev"}}}},
		}
		if module != nil {
			root["module"] = jsonMap{"people": module}
		}
		b, err := json.Marshal(root)
		if err != nil {
			t.Fatal(err)
		}
		writeFiles(t, dir, map[string]string{"main.tf.json": string(b)})
		if !started {
			initTerraform(t, tf, dir)
			started = true
		}
	}
	return write, func(args ...string) (string, error) {
		if args[0] == "show" {
			return terraformAt(url, tf, dir, args...)
		}
		return terraformAt(url, tf, dir, append(args, "-input=false", "-no-color")...)
	}
}

func peoplePool() jsonMap {
	return jsonMap{"source": "./pool", "name": "demo-dev-people", "description": "Everyone", "project": "demo", "scopes": jsonMap{"api": "Read your notes"},
		"clients": jsonMap{"web": jsonMap{"return_to": []string{"https://app.example.com/callback"}, "log_out_to": []string{"https://app.example.com/"}, "scopes": []string{"api"}}}}
}

// The pool that rdk's module makes, through the changes that a definition or a policy can
// bring: the pool stays, with nothing left to change after each, until it is let go.
func TestAUserPoolThroughItsChanges(t *testing.T) {
	t.Parallel()
	fake := newFakePools()
	server := httptest.NewServer(fake)
	defer server.Close()
	write, run := poolProject(t, server.URL)
	module := peoplePool()
	cli := jsonMap{"return_to": []string{"http://localhost:8765/callback"}, "log_out_to": []string{"http://localhost:8765/done"}, "scopes": []string{"api"}}
	for _, s := range []struct {
		name          string
		change        func()
		want, summary string
	}{
		{"new", func() {}, `CreateResource`, "7 added, 0 changed, 0 destroyed"},
		{"a client more", func() { module["clients"].(jsonMap)["cli"] = cli }, `CreateUserPoolClient`, "3 added, 0 changed, 0 destroyed"},
		{"another address", func() { cli["return_to"] = []string{"http://localhost:1/"} }, `UpdateUserPoolClient`, "0 added, 1 changed, 0 destroyed"},
		{"a scope more", func() { module["scopes"].(jsonMap)["admin"] = "Close an account" }, `UpdateResourceServer`, "0 added, 1 changed, 0 destroyed"},
		{"shorter logins", func() { module["login_days"] = 7 }, `"RefreshTokenValidity":7`, "0 added, 2 changed, 0 destroyed"},
		{"a client less", func() { delete(module["clients"].(jsonMap), "cli") }, `DeleteUserPoolClient`, "0 added, 0 changed, 3 destroyed"},
		{"another description", func() { module["description"] = "Everybody" }, `/UserPoolTags/Purpose`, "0 added, 1 changed, 0 destroyed"},
		{"a test login", func() {
			module["allow_test_logins"], module["test_logins"] = true, jsonMap{"web": jsonMap{"scopes": []string{"api"}}}
		}, `CreateUserPoolClient`, "1 added, 0 changed, 0 destroyed"},
		{"a classification", func() { module["classification"] = "protected" }, `{\"op\":\"add\",\"path\":\"/UserPoolTags/rdk:classification\",\"value\":\"protected\"}`, "0 added, 1 changed, 0 destroyed"},
		// Only the tag goes: this is the whole of what AWS is asked to change.
		{"no classification again", func() { delete(module, "classification") }, `"PatchDocument":"[{\"op\":\"remove\",\"path\":\"/UserPoolTags/rdk:classification\"}]\n"`, "0 added, 1 changed, 0 destroyed"},
		{"for another project too", func() { module["test_logins"].(jsonMap)["web"].(jsonMap)["used_by_projects"] = []string{"site"} }, `{\"op\":\"add\",\"path\":\"/UserPoolTags/rdk:test-logins-for\",\"value\":\"/site/\"}`, "0 added, 1 changed, 0 destroyed"},
		{"for one more", func() {
			module["test_logins"].(jsonMap)["web"].(jsonMap)["used_by_projects"] = []string{"site", "admin"}
		}, `/admin/site/`, "0 added, 1 changed, 0 destroyed"},
		{"for no other", func() { module["test_logins"].(jsonMap)["web"].(jsonMap)["used_by_projects"] = []string{} }, `{\"op\":\"remove\",\"path\":\"/UserPoolTags/rdk:test-logins-for\"}`, "0 added, 1 changed, 0 destroyed"},
		{"no test login", func() { module["test_logins"] = jsonMap{} }, `DeleteUserPoolClient`, "0 added, 0 changed, 1 destroyed"},
		{"no protection", func() { module["deletion_protection"] = false }, `INACTIVE`, "0 added, 1 changed, 0 destroyed"},
	} {
		s.change()
		write(module)
		out, err := run("apply", "-auto-approve")
		calls, other := fake.seen()
		if len(other) > 0 {
			t.Fatalf("%s: the provider asked for %v, which the deploy roles may lack too", s.name, other)
		}
		if err != nil {
			t.Fatalf("%s: %v\n%s\n%v", s.name, err, out, calls)
		}
		if !strings.Contains(strings.Join(calls, "\n"), s.want) || !strings.Contains(out, s.summary) {
			t.Errorf("%s: want %s and %s:\n%s\n%v", s.name, s.want, s.summary, out, calls)
		}
		if out, err := run("plan", "-detailed-exitcode"); err != nil {
			t.Errorf("%s: there is still something to change: %v\n%s", s.name, err, out)
		}
		if len(fake.pools) != 1 || fake.pools["ap-southeast-2_pool1"] == nil {
			t.Fatalf("%s: the pools are %v", s.name, fake.pools)
		}
	}
	write(nil)
	if out, err := run("apply", "-auto-approve"); err != nil || len(fake.pools)+len(fake.domains)+len(fake.clients)+len(fake.sessions) != 0 {
		t.Errorf("the pool cannot be removed: %v\n%s", err, out)
	}
	// What the deploy roles have to be allowed. The Cloud Control API asks for more with the
	// caller's permissions, which only AWS can show.
	want := []string{"CreateManagedLoginBranding", "CreateResource", "CreateResourceServer", "CreateUserPoolClient", "CreateUserPoolDomain",
		"DeleteManagedLoginBranding", "DeleteResource", "DeleteResourceServer", "DeleteUserPoolClient", "DeleteUserPoolDomain",
		"DescribeManagedLoginBranding", "DescribeManagedLoginBrandingByClient", "DescribeResourceServer", "DescribeType", "DescribeUserPoolClient", "DescribeUserPoolDomain",
		"GetResource", "GetResourceRequestStatus", "ListUserPoolClients", "ListUserPools", "UpdateResource", "UpdateResourceServer", "UpdateUserPoolClient"}
	if got := slices.Sorted(maps.Keys(fake.asked)); !slices.Equal(got, want) {
		t.Errorf("the provider asked for %q,\nwant %q", got, want)
	}
}

// A new name for a pool keeps the pool and replaces its login address. The pipeline's check
// stops that in a real plan, until the pool has no protection. A renamed environment starts with
// an empty state, so its plan has nothing to stop, unless somebody moves the state along.
func TestANewNameForAUserPoolStopsInThePipeline(t *testing.T) {
	t.Parallel()
	fake := newFakePools()
	server := httptest.NewServer(fake)
	defer server.Close()
	write, run := poolProject(t, server.URL)
	module := peoplePool()
	must := func(args ...string) string {
		t.Helper()
		write(module)
		out, err := run(args...)
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return out
	}
	type change struct {
		Type   string
		Change struct{ Actions []string }
	}
	// check is what the pipeline does with a plan: its changes, and what the check says.
	check := func() (actions map[string]string, said string, err error) {
		t.Helper()
		must("plan", "-out=p.tfplan")
		file := filepath.Join(t.TempDir(), "p.json")
		text := must("show", "-json", "p.tfplan")
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		var plan struct {
			Changes []change `json:"resource_changes"`
		}
		if err := json.Unmarshal([]byte(text), &plan); err != nil {
			t.Fatal(err)
		}
		actions = map[string]string{}
		for _, c := range plan.Changes {
			actions[c.Type] += strings.Join(c.Change.Actions, "+") + " "
		}
		out, err := exec.Command("bash", "internal/pipeline/static/scripts/check-deletions.sh", "dev", file).CombinedOutput()
		return actions, string(out), err
	}
	if _, said, err := check(); err != nil {
		t.Fatalf("a new pool is stopped: %v\n%s", err, said)
	}
	must("apply", "-auto-approve")
	// The check needs the pool in the plan also when nothing about it changes.
	if actions, said, err := check(); err != nil || !strings.Contains(actions["aws_cloudcontrolapi_resource"], "no-op no-op no-op") {
		t.Fatalf("%v: %v\n%s", actions, err, said)
	}
	for _, name := range []string{"demo-dev-folk", "demo-test-people"} { // the pool has a new name, or the environment has and its state was moved
		module["name"] = name
		actions, said, err := check()
		if err == nil || !strings.Contains(said, "a login address") || !strings.Contains(said, "demo-dev-people") || actions["aws_cognito_user_pool_domain"] != "delete+create " {
			t.Errorf("%s: %v: %v\n%s", name, actions, err, said)
		}
	}
	module["name"], module["deletion_protection"] = "demo-dev-people", false
	must("apply", "-auto-approve")
	module["name"] = "demo-dev-folk"
	if _, said, err := check(); err != nil {
		t.Fatalf("it is still stopped: %v\n%s", err, said)
	}
	must("apply", "-auto-approve")
	if len(fake.pools) != 1 || fake.domains["demo-dev-folk"] == nil {
		t.Errorf("%v, %v", fake.pools, fake.domains)
	}
	// The whole definition, with protection again: one message, about the pool.
	module["deletion_protection"] = true
	must("apply", "-auto-approve")
	module = nil
	if _, said, err := check(); err == nil || strings.Count(said, "::error::") != 1 || !strings.Contains(said, "a Cognito user pool that has") {
		t.Errorf("%v\n%s", err, said)
	}
}

// A deployment that made a pool, and then lost it, leaves one that nobody knows of. The next
// makes its own and stops before the login address, as every plan does until the other is gone.
func TestASecondUserPoolOfTheSameNameStopsTheDeployment(t *testing.T) {
	t.Parallel()
	fake := newFakePools()
	fake.pools["ap-southeast-2_lost"] = jsonMap{"UserPoolName": "demo-dev-people"}
	server := httptest.NewServer(fake)
	defer server.Close()
	write, run := poolProject(t, server.URL)
	write(peoplePool())
	for _, args := range [][]string{{"apply", "-auto-approve"}, {"plan"}} {
		out, err := run(args...)
		said := strings.Join(strings.Fields(strings.NewReplacer("│", " ", "╷", " ", "╵", " ").Replace(out)), " ")
		if err == nil || !strings.Contains(said, "There is another user pool with the name demo-dev-people: ap-southeast-2_lost. ") || !strings.Contains(said, "delete it, and deploy again") {
			t.Fatalf("%v: want it stopped, with the other pool's ID: %v\n%s", args, err, out)
		}
		if len(fake.domains) != 0 || len(fake.pools) != 2 {
			t.Fatalf("%v: %v, %v", args, fake.pools, fake.domains)
		}
	}
	fake.mu.Lock()
	delete(fake.pools, "ap-southeast-2_lost")
	fake.mu.Unlock()
	if out, err := run("apply", "-auto-approve"); err != nil || len(fake.domains) != 1 || len(fake.pools) != 1 {
		t.Errorf("it is still stopped: %v\n%s", err, out)
	}
}

// A function that answers people's calls of an API can have the details of their pool: the API
// needs the function and the pool, and the pool needs neither, so Terraform can order them.
func TestAFunctionBehindAnAPIHasItsUserPool(t *testing.T) {
	tf, err := exec.LookPath("terraform")
	if err != nil {
		if os.Getenv("RDK_REQUIRE_TOOLS") != "" {
			t.Fatal("terraform is not installed")
		}
		t.Skip("terraform is not installed; CI installs it")
	}
	t.Parallel()
	server := httptest.NewServer(newFakePools())
	defer server.Close()
	p := newDeployedProject(t, tf, server.URL, "demo", map[string]string{
		"go.mod":        "module example.com/demo\n\ngo 1.26\n",
		"rdk/core.yaml": "kind: http-api\nname: core\ndescription: d\nopenapi: api/openapi.yaml\n",
		"rdk/me.yaml":   "kind: lambda\nname: me\ndescription: d\nconnections:\n  people: [{ apps: [web] }, { apps: [phone-app, web] }]\n",
		"rdk/people.yaml": "kind: user-pool\nname: people\ndescription: d\nscopes: { api: Use it, admin: Run it }\nclients:\n" +
			"  web: { description: d, return_to: [\"https://app.example.com/a\"], log_out_to: [\"https://app.example.com/\"], scopes: [api] }\n" +
			"  phone-app: { description: d, return_to: [\"https://app.example.com/b\"], log_out_to: [\"https://app.example.com/\"] }\n",
		"api/openapi.yaml": `openapi: 3.1.0
info: { title: t, version: "1" }
x-rdk-function: me
security: [{ login: [api] }]
components: { securitySchemes: { login: { type: http, scheme: bearer, x-rdk-auth: token, x-rdk-user-pool: people } } }
paths:
  /me:
    get: { operationId: getMe, responses: { "200": { description: d } } }
`,
		".rdk/build/me.zip": "not really a zip",
	})
	out, err := p.run(t, "plan.sh")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	// The variables are not known before the deployment, as the pool's ID is not. What they are is
	// in the tests of the pool's module and of what rdk apply writes.
	for _, want := range []string{`module.core.aws_apigatewayv2_authorizer.this["people"]`, "module.me.aws_lambda_function.this", `module.people.aws_cognito_user_pool_client.this["phone-app"]`} {
		if !strings.Contains(out, want) {
			t.Errorf("the plan does not have %s:\n%s", want, out)
		}
	}
}
