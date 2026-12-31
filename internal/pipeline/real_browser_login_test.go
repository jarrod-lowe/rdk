package pipeline

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jarrod-lowe/rdk/internal/testfile"
	"github.com/jarrod-lowe/rdk/internal/testkit"
)

func init() { testkit.OwnModule() }

// browser-tests.sh with a login: the real program that gets a token, from a Cognito of this test's,
// and the real stand-in for the login pages, with a small app that logs in as apps do.

const (
	realLoginHost   = "acme-dev-people.auth.ap-southeast-2.amazoncognito.com"
	realCognitoHost = "cognito-idp.ap-southeast-2.amazonaws.com"
	realClient      = "thetestlogin"
	webClient       = "thewebapp"
)

// realLogin is Cognito, as far as the program that gets a token goes, and an API that takes the tokens.
type realLogin struct {
	mu      sync.Mutex
	secrets map[string]string // by ID
	tokens  []string
	off     string // the definition whose environment has no test logins
	pages   int    // requests for the login pages, which nothing should send
}

func (l *realLogin) how(definition string) string {
	if definition == l.off {
		return "off"
	}
	return `{"client_id":"` + realClient + `","login_url":"https://` + realLoginHost + `","pool_id":"ap-southeast-2_Fake"}`
}

func random() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// answer answers for the login's host, Cognito's and the APIs, and leaves the others.
func (l *realLogin) answer(w http.ResponseWriter, r *http.Request, host string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	part := func(claims map[string]any) string {
		b, _ := json.Marshal(claims)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	switch {
	case host == realCognitoHost:
		var in struct{ ClientSecretId, ClientId string }
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.ClientId != realClient || !strings.Contains(r.Header.Get("Authorization"), "Credential=AKIDMINE/") {
			http.Error(w, `{"__type":"NotAuthorizedException"}`, http.StatusBadRequest)
			return true
		}
		switch _, action, _ := strings.Cut(r.Header.Get("X-Amz-Target"), "."); action {
		case "AddUserPoolClientSecret":
			id, secret := random(), random()
			l.secrets[id] = secret
			_, _ = fmt.Fprintf(w, `{"ClientSecretDescriptor":{"ClientSecretId":%q,"ClientSecretValue":%q}}`, id, secret)
		case "DeleteUserPoolClientSecret":
			delete(l.secrets, in.ClientSecretId)
			_, _ = io.WriteString(w, "{}")
		}
	case host == realLoginHost && r.URL.Path == "/oauth2/token" && r.Method == http.MethodPost:
		client, secret, _ := r.BasicAuth()
		known := false
		for _, s := range l.secrets {
			known = known || s == secret
		}
		if client != realClient || !known {
			http.Error(w, `{"error":"invalid_client"}`, http.StatusBadRequest)
			return true
		}
		now := time.Now().Unix()
		token := part(map[string]any{"alg": "RS256", "kid": "x"}) + "." + part(map[string]any{"iss": "https://" + realCognitoHost + "/ap-southeast-2_Fake", "sub": realClient, "client_id": realClient,
			"token_use": "access", "scope": "people/api", "iat": now, "exp": now + 900, "jti": random()}) + "." + random()
		l.tokens = append(l.tokens, token)
		_, _ = fmt.Fprintf(w, `{"access_token":%q,"expires_in":900,"token_type":"Bearer"}`, token)
	case host == realLoginHost:
		l.pages++
		http.Error(w, "the real login pages", http.StatusTeapot)
	case (host == "api.test" || host == "wrong.test") && r.URL.Path == "/v1/me":
		// A right API lets the site's script read the answer, and says so before a request with a token.
		// The other one forgot.
		if host == "api.test" {
			w.Header().Set("Access-Control-Allow-Origin", r.Header.Get("Origin"))
			w.Header().Set("Access-Control-Allow-Headers", "authorization")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return true
		}
		for _, token := range l.tokens {
			if r.Header.Get("Authorization") == "Bearer "+token {
				_, _ = io.WriteString(w, "Welcome, the test login")
				return true
			}
		}
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
	default:
		return false
	}
	return true
}

// inFrontOfGo puts a go in front of the real one. It builds the program as it is, and gives it this
// test's certificate and a proxy that leads all of its connections to the test's server. The program
// itself has no way in for tests.
func (l *realLogin) inFrontOfGo(t *testing.T, s *sandbox, port int, ca string) {
	t.Helper()
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		to, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil || r.Method != http.MethodConnect {
			http.Error(w, "no", http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusOK)
		from, read, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		// The server may have read the first bytes of the tunnel already, so not from the connection itself.
		go func() { _, _ = io.Copy(to, read); _ = to.Close() }()
		_, _ = io.Copy(from, to)
		_ = from.Close()
	}))
	t.Cleanup(proxy.Close)
	body := `#!/usr/bin/env bash
` + goTool + ` "$@" || exit
while [ "$1" != -o ]; do shift; done
mv "$2" "$2.real"
cat >"$2" <<X
#!/usr/bin/env bash
export HTTPS_PROXY=` + proxy.URL + ` https_proxy=` + proxy.URL + ` NO_PROXY= no_proxy= SSL_CERT_FILE='` + ca + `' AWS_CA_BUNDLE=
exec "$2.real"
X
chmod +x "$2"
`
	if err := testfile.Write(filepath.Join(s.bin, "go"), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	s.set("AWS_ACCESS_KEY_ID=AKIDMINE", "AWS_SECRET_ACCESS_KEY=mine", "AWS_SESSION_TOKEN=", "AWS_PROFILE=")
}

// loginPage is the small app: a button to log in, code with PKCE, and a page for whoever is logged in.
// It asks API, and can get new tokens and log out.
const loginPage = `<!doctype html><title>x</title><body><h1>An app</h1><p id="said"></p><div id="in"></div>
<script type="module">
const login = "https://` + realLoginHost + `", client = "` + webClient + `", back = location.origin + "/";
const base64url = (bytes) => btoa(String.fromCharCode(...new Uint8Array(bytes))).replaceAll("+", "-").replaceAll("/", "_").replaceAll("=", "");
const random = () => base64url(crypto.getRandomValues(new Uint8Array(32)));
const said = (text) => { document.querySelector("#said").textContent = text; };
const button = (name, press) => {
  const it = document.createElement("button");
  it.textContent = name;
  it.onclick = () => press().catch((error) => said("it failed: " + error.message));
  document.querySelector("#in").append(it);
};
const post = async (path, values) => {
  const answer = await fetch(login + path, { method: "POST", headers: { "Content-Type": "application/x-www-form-urlencoded" }, body: new URLSearchParams({ client_id: client, ...values }) });
  const text = await answer.text();
  if (!answer.ok) throw new Error(JSON.parse(text).error);
  return text && JSON.parse(text);
};
const show = async () => {
  const answer = await fetch("API", { headers: { Authorization: "Bearer " + tokens.access_token } });
  if (!answer.ok) throw new Error("the API answered " + answer.status);
  said(await answer.text());
};
let tokens;
const asked = new URLSearchParams(location.search);
const kept = JSON.parse(sessionStorage.getItem("login") ?? "{}");
history.replaceState(null, "", "/");
if (asked.has("error")) {
  said("the login failed: " + asked.get("error"));
} else if (asked.has("code") && asked.get("state") !== kept.state) {
  said("it is not the login that this page asked for");
} else if (asked.has("code")) {
  try {
    tokens = await post("/oauth2/token", { grant_type: "authorization_code", code: asked.get("code"), redirect_uri: back, code_verifier: kept.verifier });
    window.tokens = tokens;
    const id = JSON.parse(atob(tokens.id_token.split(".")[1].replaceAll("-", "+").replaceAll("_", "/")));
    if (id.nonce !== kept.nonce || id.aud !== client) throw new Error("the ID token is another's");
    await show();
  } catch (error) {
    said("it failed: " + error.message);
  }
  button("Again", async () => { tokens = window.tokens = await post("/oauth2/token", { grant_type: "refresh_token", refresh_token: tokens.refresh_token }); await show(); said(document.querySelector("#said").textContent + ", again"); });
  button("Log out", async () => { await post("/oauth2/revoke", { token: tokens.refresh_token }); location.assign(login + "/logout?" + new URLSearchParams({ client_id: client, logout_uri: back })); });
}
if (!tokens) button("Log in", async () => {
  const verifier = random(), state = random(), nonce = random();
  sessionStorage.setItem("login", JSON.stringify({ verifier, state, nonce }));
  const code_challenge = base64url(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(verifier)));
  location.assign(login + "/oauth2/authorize?" + new URLSearchParams({ response_type: "code", client_id: client, redirect_uri: back, scope: "openid people/api", state, nonce, code_challenge, code_challenge_method: "S256" }));
});
</script>`

// ready is the test that rdk writes, once its user has done what it says there.
func ready(t *testing.T, s *sandbox, definition string) {
	t.Helper()
	file := "browser-tests/" + definition + "/logs-in.spec.ts"
	text := s.file(filepath.Join(s.repo, file))
	var kept []string
	for _, line := range strings.SplitAfter(text, "\n") {
		if !strings.Contains(line, "test.skip(true") {
			kept = append(kept, line)
		}
	}
	if len(kept) != strings.Count(text, "\n") {
		t.Fatalf("there is not one line to take out:\n%s", text)
	}
	s.write(file, strings.Join(kept, ""))
}

// Before any test runs, as those that run side by side read site.
func init() {
	page := func(api string) string { return strings.Replace(loginPage, `"API"`, `"https://`+api+`:PORT/v1/me"`, 1) }
	for _, name := range []string{"app", "seed", "off", "leaks"} {
		site[name+".test/"] = page("api.test")
	}
	site["cors.test/"] = page("wrong.test")
	site["cors.test/other"], site["app.test/other"] = "hello", "hello"
}

func TestRealBrowserLogin(t *testing.T) {
	t.Parallel()
	pool := &realLogin{secrets: map[string]string{"first": "nobody knows it"}, off: "off"}
	s, outputs := browserRepoWith(t, pool, "app", "seed", "off", "cors", "leaks")
	const imports = `import { readFileSync, readdirSync } from "node:fs";
import { expect, test } from "../../rdk-managed/browser-tests/rdk.ts";
declare const process: { env: Record<string, string> };
declare const window: { tokens: Record<string, any> };
`
	ready(t, s, "off")
	ready(t, s, "cors")
	// The app of a user can do more than the first test looks at, and so can the stand-in.
	s.write("browser-tests/app/app.spec.ts", imports+`
const logIn = async (page: any) => {
  await page.goto("/");
  await page.getByRole("button", { name: "Log in" }).click();
  await expect(page.getByText("Welcome, the test login")).toBeVisible();
};
// post sends a form from the page, as an app of the site does, so the browser checks CORS.
const post = (page: any, path: string, form: Record<string, string>): Promise<any> => page.evaluate(async ([url, form]: any) => {
  const answer = await fetch(url, { method: "POST", body: new URLSearchParams(form) });
  return { status: answer.status, ...JSON.parse((await answer.text()) || "{}") };
}, ["https://`+realLoginHost+`" + path, form]);

test("gets tokens as Cognito gives them", async ({ page, login }) => {
  expect(login).toEqual({ address: "https://`+realLoginHost+`" });
  await logIn(page);
  const tokens = await page.evaluate(() => window.tokens);
  expect(Object.keys(tokens).sort()).toEqual(["access_token", "expires_in", "id_token", "refresh_token", "token_type"]);
  expect(tokens["token_type"]).toBe("Bearer");
  expect(tokens["expires_in"]).toBeLessThanOrEqual(900);
  expect(tokens["expires_in"]).toBeGreaterThan(300);
  const [head, claims, signature] = tokens["id_token"].split(".");
  const read = (text: string) => JSON.parse(atob(text.replaceAll("-", "+").replaceAll("_", "/")));
  expect(read(head)).toEqual({ kid: "made-up-by-rdk", alg: "RS256" });
  expect(signature).toMatch(/^[\w-]{342}$/);
  expect(read(claims)).toEqual({ iss: "https://`+realCognitoHost+`/ap-southeast-2_Fake", sub: "`+realClient+`", aud: "`+webClient+`", token_use: "id",
    auth_time: expect.any(Number), iat: expect.any(Number), exp: expect.any(Number), "cognito:username": "`+realClient+`", nonce: expect.any(String) });
});

test("gets new tokens, and logs out", async ({ page, login: _, problems }) => {
  await logIn(page);
  const first = await page.evaluate(() => window.tokens["refresh_token"]);
  await page.getByRole("button", { name: "Again" }).click();
  await expect(page.getByText("Welcome, the test login, again")).toBeVisible();
  const second = await page.evaluate(() => window.tokens["refresh_token"]);
  expect(second).not.toBe(first);
  await page.getByRole("button", { name: "Log out" }).click();
  await expect(page.getByRole("button", { name: "Log in" })).toBeVisible();
  expect(new URL(page.url()).pathname).toBe("/");
  for (const token of [first, second]) {
    expect(await post(page, "/oauth2/token", { grant_type: "refresh_token", client_id: "`+webClient+`", refresh_token: token })).toEqual({ status: 400, error: "invalid_grant" });
  }
  expect(await problems()).toEqual([]);
});

test("the app does not take another's login", async ({ page, login: _ }) => {
  await page.goto("/?code=x&state=y");
  await expect(page.getByText("it is not the login that this page asked for")).toBeVisible();
});

const right = { response_type: "code", client_id: "`+webClient+`", scope: "openid", state: "a state", code_challenge: "E9Melhoa2OwvFrEGo1ZQqtoB1K6gqOK3dOyBN5Xxxx4", code_challenge_method: "S256" };

test("refuses what Cognito refuses", async ({ page, login, baseURL }) => {
  const back = baseURL + "/other";
  const comesBack = async (change: Record<string, string>) => {
    await page.goto(login.address + "/oauth2/authorize?" + new URLSearchParams({ ...right, redirect_uri: back, ...change }));
    expect(page.url().startsWith(back)).toBe(true);
    return Object.fromEntries(new URL(page.url()).searchParams);
  };
  expect(await comesBack({})).toEqual({ code: expect.any(String), state: "a state" });
  for (const change of [{ code_challenge: "" }, { code_challenge_method: "plain" }, { response_type: "" }]) {
    expect(await comesBack(change)).toMatchObject({ error: "invalid_request", state: "a state" });
  }
  expect(await comesBack({ response_type: "token" })).toMatchObject({ error: "unauthorized_client" });
  expect(await comesBack({ prompt: "none" })).toMatchObject({ error: "login_required" });
  for (const redirect_uri of ["", "http://app.test/", "/other"]) {
    const answer = await page.goto(login.address + "/oauth2/authorize?" + new URLSearchParams({ ...right, redirect_uri }));
    expect(answer?.status()).toBe(400);
  }
  expect((await page.goto(login.address + "/login"))?.status()).toBe(404);
  // As a page has no CORS, a script that asks for one is refused.
  await page.goto("/other");
  expect(await page.evaluate((url: string) => fetch(url).then(() => "read", () => "refused"), login.address + "/oauth2/authorize")).toBe("refused");
});

test("a code is for one app, one address and one try", async ({ page, login, baseURL }) => {
  const back = baseURL + "/other", verifier = "a-verifier-of-more-than-forty-three-characters";
  const challenge = await (async () => {
    await page.goto("/other");
    return page.evaluate(async (text: string) => btoa(String.fromCharCode(...new Uint8Array(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(text))))).replaceAll("+", "-").replaceAll("/", "_").replaceAll("=", ""), verifier);
  })();
  const change = async (values: Record<string, string>) => {
    await page.goto(login.address + "/oauth2/authorize?" + new URLSearchParams({ ...right, redirect_uri: back, code_challenge: challenge }));
    const code = new URL(page.url()).searchParams.get("code") ?? "";
    const form = { grant_type: "authorization_code", client_id: "`+webClient+`", redirect_uri: back, code_verifier: verifier, code, ...values };
    return [await post(page, "/oauth2/token", form), await post(page, "/oauth2/token", form)];
  };
  const [first, second] = await change({});
  expect(first.status).toBe(200);
  expect(second).toEqual({ status: 400, error: "invalid_grant" });
  expect((await change({ code_verifier: verifier + "x" }))[0]).toEqual({ status: 400, error: "invalid_grant" });
  expect((await change({ client_id: "another" }))[0]).toEqual({ status: 400, error: "invalid_grant" });
  expect((await change({ redirect_uri: baseURL + "/" }))[0]).toEqual({ status: 400, error: "unauthorized_client" });
  expect((await change({ grant_type: "password" }))[0]).toEqual({ status: 400, error: "unsupported_grant_type" });
  expect((await change({ grant_type: "" }))[0]).toEqual({ status: 400, error: "invalid_request" });
});

test("only the browser trusts the stand-in", async ({ page, request, login }) => {
  expect(Object.keys(process.env).filter((name) => name.includes("TOKEN"))).toEqual([]);
  // Node says it in either way: its client can close the connection before it reads why.
  await expect(request.get(login.address + "/oauth2/authorize")).rejects.toThrow(/self.signed certificate|ECONNRESET/);
  await expect(page.goto("https://other.test/")).rejects.toThrow("ERR_TUNNEL_CONNECTION_FAILED");
});
`)
	// What a careless test, or one that fails, says of the token.
	s.write("browser-tests/leaks/leaks.spec.ts", imports+`
const logIn = async (page: any): Promise<string> => {
  await page.goto("/");
  await page.getByRole("button", { name: "Log in" }).click();
  await expect(page.getByText("Welcome, the test login")).toBeVisible();
  return page.evaluate(() => window.tokens["access_token"]);
};
test("the console", async ({ page, login: _ }) => {
  const token = await logIn(page);
  console.log("in the console: " + token);
  console.log({ Authorization: "Bearer " + token });
  console.error("its end: " + token.slice(-43));
});
test("the page", async ({ page, login: _ }) => {
  const token = await logIn(page);
  await page.evaluate((text: string) => { document.querySelector("#said")!.textContent = text; }, token);
  await expect(page.locator("#said")).toHaveText("Welcome", { timeout: 500 });
});
test("an assertion", async ({ page, login: _ }) => {
  expect({ token: await logIn(page) }).toEqual({ token: "x" });
});
test("a request", async ({ page, request, login }) => {
  const token = await logIn(page);
  await request.get(login.address + "/?" + token, { headers: { Authorization: "Bearer " + token } });
});
test("an answer", async ({ page, request, login: _ }) => {
  const token = await logIn(page);
  await expect(await request.get("https://api.test:1/?" + token, { headers: { Authorization: "Bearer " + token } })).toBeOK();
});
test("a reason", async ({ page, login: _ }) => {
  test.skip(true, await logIn(page));
});
const all = readdirSync("/proc").filter((name) => /^\d+$/.test(name)).map((name) => { try { return readFileSync("/proc/" + name + "/environ", "utf8"); } catch { return ""; } }).join("\0");
test("a name with " + (/RDK_LOGIN_TOKEN=([^\0]+)/.exec(all)?.[1] ?? "nothing"), () => {});
`)
	ready(t, s, "seed")

	code, out := s.run("browser-tests.sh", "dev", "--outputs", outputs)
	if code != 1 || !strings.Contains(out, "error: these tests of dev failed: cors, leaks\n") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	of := said(out)
	mustContain(t, "app", of["app"], "the tests app passed in dev: ", "passed   app.spec.ts: gets new tokens, and logs out",
		"skipped  logs-in.spec.ts: someone logs in: this file does not say yet what to press, and what the page then shows",
		"the stand-in for the login pages refused /oauth2/authorize: code_challenge_method is not S256: an app without a secret needs PKCE")
	mustNotContain(t, "app", of["app"], "FAILED")
	mustContain(t, "seed", of["seed"], "passed   logs-in.spec.ts: someone logs in", "the tests seed passed in dev: ")
	mustContain(t, "off", of["off"], "skipped  logs-in.spec.ts: someone logs in: test logins are off in this environment", "the tests off passed in dev: opens.spec.ts: the page opens. Skipped: logs-in.spec.ts: someone logs in\n")
	mustContain(t, "cors", of["cors"], "FAILED   logs-in.spec.ts: someone logs in", "Welcome", "found something wrong in dev: logs-in.spec.ts: someone logs in")
	mustContain(t, "leaks", of["leaks"], "in the console: (the login token)\n", "Bearer (the login token)", "its end: (the login token)\n", "FAILED   leaks.spec.ts: the page", "FAILED   leaks.spec.ts: an assertion", "FAILED   leaks.spec.ts: a request", "FAILED   leaks.spec.ts: an answer", "Authorization: Bearer (the login token)",
		"skipped  leaks.spec.ts: a reason: (the login token)", "a name with (the login token)")

	pool.mu.Lock()
	defer pool.mu.Unlock()
	if len(pool.tokens) != 4 || len(pool.secrets) != 1 || pool.pages != 0 {
		t.Errorf("%d tokens, %d secrets are left, and the real login pages had %d requests", len(pool.tokens), len(pool.secrets), pool.pages)
	}
	for _, token := range pool.tokens {
		signature := token[strings.LastIndex(token, ".")+1:]
		if strings.Contains(out, signature) || strings.Contains(out, token[:60]) {
			t.Errorf("the output has a token:\n%s", out)
		}
	}
}
