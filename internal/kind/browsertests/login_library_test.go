package browsertests

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha512"
	"encoding/base64"
	"io"
	"net/http"
	"os"
	"testing"
	"time"
)

// A library that apps log in with, as jmail-web does. Only this test uses it, and no project gets it.
// To raise it, change the address, and take the hash from `npm view oauth4webapi@<version> dist.integrity`.
const (
	libraryURL    = "https://registry.npmjs.org/oauth4webapi/-/oauth4webapi-3.8.9.tgz"
	librarySHA512 = "gyn4jpaxyYFm1epl3mwqc1sFShLjT9eq/63JW+Nvk286Lz6FC72pVv/SyhJHxo+sQiHEcjIHs4TtFKX/+Md07A=="
)

// libraryTest logs in with the library and none of its checks changed.
const libraryTest = `
import assert from "node:assert/strict";
import https from "node:https";
import net from "node:net";
import * as oauth from "./oauth4webapi.mjs";
import { standIn } from "./login.mjs";

const token = "h." + Buffer.from(JSON.stringify({ iss: "https://pool.test", sub: "tester", exp: Math.floor(Date.now() / 1000) + 900 })).toString("base64url") + ".s";
const login = standIn("https://login.test", token, { say: () => {} });
const server = net.createServer((socket) => login.answer(socket)).listen(0, "127.0.0.1");
await new Promise((done) => server.on("listening", done));

// In the place of fetch, which would look for login.test.
const ask = (url, { method = "GET", headers = {}, body } = {}) => new Promise((done, failed) => {
  const { pathname, search } = new URL(url);
  const request = https.request({ port: server.address().port, host: "127.0.0.1", rejectUnauthorized: false, path: pathname + search, method, headers: Object.fromEntries(new Headers(headers)) }, (answer) => {
    const parts = [];
    answer.on("data", (part) => parts.push(part)).on("end", () => done(new Response(Buffer.concat(parts), { status: answer.statusCode, headers: answer.headers })));
  });
  request.on("error", failed).end(body?.toString());
});
const through = { [oauth.customFetch]: ask };

const pool = { issuer: "https://pool.test", token_endpoint: "https://login.test/oauth2/token", jwks_uri: "https://pool.test/jwks.json" };
const app = { client_id: "web" }, back = "https://app.test/callback";
const verifier = oauth.generateRandomCodeVerifier(), state = oauth.generateRandomState(), nonce = oauth.generateRandomNonce();
const exchange = async () => {
  const asked = { response_type: "code", client_id: "web", redirect_uri: back, scope: "openid", state, nonce, code_challenge: await oauth.calculatePKCECodeChallenge(verifier), code_challenge_method: "S256" };
  const { headers } = await ask("https://login.test/oauth2/authorize?" + new URLSearchParams(asked));
  const code = oauth.validateAuthResponse(pool, app, new URL(headers.get("location")), state);
  return oauth.authorizationCodeGrantRequest(pool, app, oauth.None(), code, back, verifier, through);
};

// The library takes the answer, with the nonce of this login and no other, and the answer to a refresh.
const response = await exchange();
const tokens = await oauth.processAuthorizationCodeResponse(pool, app, response, { expectedNonce: nonce, requireIdToken: true });
assert.equal(tokens.access_token, token);
assert.equal(oauth.getValidatedIdTokenClaims(tokens).nonce, nonce);
await assert.rejects(exchange().then((other) => oauth.processAuthorizationCodeResponse(pool, app, other, { expectedNonce: "another", requireIdToken: true })), /unexpected ID Token "nonce" claim value/);
const refreshed = await oauth.processRefreshTokenResponse(pool, app, await oauth.refreshTokenGrantRequest(pool, app, oauth.None(), tokens.refresh_token, through));
assert.equal(oauth.getValidatedIdTokenClaims(refreshed).sub, "tester");

// The header is as Cognito's, and the signature as long as one of its keys makes.
const [head, , signature] = tokens.id_token.split(".");
const { kid, ...rest } = JSON.parse(Buffer.from(head, "base64url").toString());
assert.deepEqual(rest, { alg: "RS256" });
assert.equal(typeof kid === "string" && kid !== "", true);
assert.equal(Buffer.from(signature, "base64url").length, 256);

// An app that checks the signature refuses it: the pool has no such key, and no key made this signature.
const { publicKey } = await crypto.subtle.generateKey({ name: "RSASSA-PKCS1-v1_5", modulusLength: 2048, publicExponent: new Uint8Array([1, 0, 1]), hash: "SHA-256" }, true, ["sign", "verify"]);
const key = { ...(await crypto.subtle.exportKey("jwk", publicKey)), alg: "RS256", use: "sig", key_ops: undefined };
const checkWith = (id) => oauth.validateApplicationLevelSignature({ ...pool }, response, { [oauth.customFetch]: async () => Response.json({ keys: [{ ...key, kid: id }] }) });
await assert.rejects(checkWith("the pool's own"), /no applicable keys found/);
await assert.rejects(checkWith(kid), /JWT signature verification failed/);
console.log("all of it ran");
process.exit();
`

func TestALoginLibraryTakesTheStandInsAnswer(t *testing.T) {
	t.Parallel()
	runWithLogin(t, map[string][]byte{"oauth4webapi.mjs": loginLibrary(t), "test.mjs": []byte(libraryTest)})
}

// loginLibrary is the library's code, which is one file and uses no other package.
func loginLibrary(t *testing.T) []byte {
	t.Helper()
	client := http.Client{Timeout: time.Minute}
	r, err := client.Get(libraryURL)
	if err != nil {
		noLibrary(t, err.Error())
	}
	defer func() { _ = r.Body.Close() }()
	packed, err := io.ReadAll(r.Body)
	if err != nil || r.StatusCode != http.StatusOK {
		noLibrary(t, r.Status)
	}
	if sum := sha512.Sum512(packed); base64.StdEncoding.EncodeToString(sum[:]) != librarySHA512 {
		t.Fatalf("%s is not what it was", libraryURL)
	}
	unzipped, err := gzip.NewReader(bytes.NewReader(packed))
	if err != nil {
		t.Fatal(err)
	}
	for files := tar.NewReader(unzipped); ; {
		file, err := files.Next()
		if err != nil {
			t.Fatalf("looking for the library's code: %v", err)
		}
		if file.Name == "package/build/index.js" {
			code, err := io.ReadAll(files)
			if err != nil {
				t.Fatal(err)
			}
			return code
		}
	}
}

func noLibrary(t *testing.T, why string) {
	t.Helper()
	if os.Getenv("RDK_REQUIRE_TOOLS") != "" {
		t.Fatalf("RDK_REQUIRE_TOOLS is set, and oauth4webapi cannot be had: %s", why)
	}
	t.Skipf("NOT TESTED: oauth4webapi cannot be had. Set RDK_REQUIRE_TOOLS=1 to make this a failure. %s", why)
}
