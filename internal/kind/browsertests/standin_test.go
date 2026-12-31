package browsertests

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// standInTest is what takes minutes, with a clock of its own. The rest of the stand-in is tested in
// the browser (package pipeline, real_browser_login_test.go).
const standInTest = `
import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import https from "node:https";
import net from "node:net";
import { standIn } from "./login.mjs";

let time = 1_800_000_000_000;
const token = "h." + Buffer.from(JSON.stringify({ iss: "https://pool", sub: "tester", exp: time / 1000 + 900 })).toString("base64url") + ".the-signature";
const said = [];
const login = standIn("https://login.test", token, { now: () => time, say: (text) => said.push(text) });
const server = net.createServer((socket) => login.answer(socket)).listen(0, "127.0.0.1");
await new Promise((done) => server.on("listening", done));

const ask = (path, form, headers) => new Promise((done, failed) => {
  const request = https.request({ port: server.address().port, host: "127.0.0.1", rejectUnauthorized: false, path, method: form ? "POST" : "GET", headers: { ...(form && { "content-type": "application/x-www-form-urlencoded" }), ...headers } }, (answer) => {
    let body = "";
    answer.on("data", (chunk) => (body += chunk)).on("end", () => done({ status: answer.statusCode, headers: answer.headers, body: body && JSON.parse(body) }));
  });
  request.on("error", failed).end(form && new URLSearchParams(form).toString());
});
const back = "https://app.test/callback?from=here", verifier = "v".repeat(43);
const code = async (more = {}) => {
  const asked = { response_type: "code", client_id: "web", redirect_uri: back, code_challenge_method: "S256", code_challenge: createHash("sha256").update(verifier).digest("base64url"), ...more };
  const to = new URL((await ask("/oauth2/authorize?" + new URLSearchParams(asked))).headers.location);
  assert.equal(to.searchParams.get("from"), "here");
  assert.equal(to.searchParams.has("state"), false);
  return to.searchParams.get("code");
};
const exchange = (code) => ask("/oauth2/token", { grant_type: "authorization_code", client_id: "web", redirect_uri: back, code_verifier: verifier, code });
const refresh = (refresh_token) => ask("/oauth2/token", { grant_type: "refresh_token", client_id: "web", refresh_token });
const refused = { status: 400, body: { error: "invalid_grant" } };
const same = (answer, want) => assert.deepEqual({ status: answer.status, body: answer.body }, want);

// A code is good for five minutes.
const [good, old] = [await code(), await code()];
time += 299_000;
const first = await exchange(good);
assert.equal(first.body.access_token, token);
assert.equal(first.body.expires_in, 601);
assert.equal(first.body.id_token !== undefined, true); // without a scope, an app gets all it may have
time += 2_000;
same(await exchange(old), refused);
assert.equal("id_token" in (await exchange(await code({ scope: "people/api" }))).body, false);

// A refresh token that was used is good for a minute more, and no use of it makes that longer.
time += 3_600_000;
const second = await refresh(first.body.refresh_token);
assert.equal(second.status, 200);
assert.equal(second.body.expires_in, 0); // no token can be had that is newer than the one
time += 59_000;
assert.equal((await refresh(first.body.refresh_token)).status, 200);
time += 2_000;
same(await refresh(first.body.refresh_token), refused);

// Revoking one ends the login that it came of, and no other. One that is no good is no mistake.
const other = await exchange(await code());
const third = await refresh(second.body.refresh_token);
assert.deepEqual((await ask("/oauth2/revoke", { client_id: "web", token: third.body.refresh_token })).status, 200);
for (const one of [second, third]) same(await refresh(one.body.refresh_token), refused);
assert.equal((await ask("/oauth2/revoke", { client_id: "web", token: "none" })).status, 200);
assert.equal((await refresh(other.body.refresh_token)).status, 200);

assert.equal((await ask("/logout?client_id=web&logout_uri=" + encodeURIComponent("https://app.test/"))).headers.location, "https://app.test/");
for (const path of ["/logout?client_id=web", "/logout?client_id=web&logout_uri=http://app.test/", "/logout?logout_uri=https://app.test/"]) assert.equal((await ask(path)).status, 400);

// CORS is as Cognito has it: for the calls, and not for the pages.
const form = { client_id: "web" };
for (const [path, values, open] of [["/oauth2/token", form, true], ["/oauth2/revoke", form, true], ["/logout", undefined, false], ["/oauth2/authorize", undefined, false]]) {
  for (const origin of ["https://app.test", "https://other.test"]) {
    const { headers } = await ask(path, values, { origin });
    assert.equal(headers["access-control-allow-origin"], open ? origin : undefined);
    assert.equal(headers["access-control-allow-credentials"], open ? "true" : undefined);
  }
  assert.equal((await ask(path, values)).headers["access-control-allow-origin"], undefined);
}
assert.equal(said.join().includes("the-signature"), false);
assert.throws(() => standIn("https://login.test", "not.a.token"), (error) => !String(error.stack).includes("not.a.token"));
console.log("all of it ran");
process.exit();
`

func TestTheStandInKeepsCognitosTimes(t *testing.T) {
	t.Parallel()
	runWithLogin(t, map[string][]byte{"test.mjs": []byte(standInTest)})
}

// runWithLogin runs test.mjs, with these files and the stand-in beside it.
func runWithLogin(t *testing.T, files map[string][]byte) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal("node is not installed, and the stand-in for the login pages must not pass without a test of it")
	}
	dir := t.TempDir()
	if files["login.mjs"], err = runtimeFS.ReadFile("runtime/login.mjs"); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out, err := exec.CommandContext(t.Context(), node, filepath.Join(dir, "test.mjs")).CombinedOutput()
	if err != nil || string(out) != "all of it ran\n" {
		t.Errorf("%v\n%s", err, out)
	}
}
