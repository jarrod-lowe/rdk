# Tests of a site in a browser

**Status:** approved on 30 December 2026 (DD-63). It was built in [three parts](#what-is-built), and a live test in AWS passed on 31 December: see
[What was tested](#what-was-tested). It builds on the tests of a deployment (`2026-12-29-deploy-tests-design.md`) and on the container for npm
packages (`2026-12-30-typescript-design.md`).

After the pipeline has deployed an environment, it opens the site in a real browser and runs the project's own Playwright tests. If they fail in development or stage,
production is not deployed.

## What is built

| Part | What | |
| --- | --- | --- |
| 1 | The kind, the container, the job, and the test that opens the page | Built |
| 2 | [Logging in](#logging-in), with a test login of a pool in the same project | Built |
| 3 | [Another project's login](#another-projects-login), which needs a new version of the deploy roles | Built |

## The definition

```yaml
kind: browser-tests
name: pages
description: Checks that the app opens after each deployment
connections:
  site: [{}]
```

- `connections` has to name one `cdn` (`connection-missing`). A second one is refused (`connection-key-collision`), as `/` in a test is a page of the one site.
- It may name one [test login](#logging-in) of a `user-pool` or an `external-user-pool` too, and nothing else (`connection-target-refused`).
- The name has at most 32 small letters, digits and dashes, as it is a directory.
- Only this kind can connect to a `cdn`. What it gets is the address.
- A project can have several definitions. They run one after another in the same job, each in containers of its own.

## The files

| | Whose | What |
| --- | --- | --- |
| `rdk-managed/browser-tests/` | rdk's | Playwright's version and lock file, its settings, the relay, and `rdk.ts`, which tests import |
| `rdk-managed/browser-login/` | rdk's | The program that gets a token, if a definition has a login |
| `browser-tests/pages/opens.spec.ts` | The user's | The first test |
| `browser-tests/pages/logs-in.spec.ts` | The user's | The test that logs in, if the definition has a login |

rdk writes the last two once for each definition, and never changes them.

| What the user does | What happens |
| --- | --- |
| Deletes the file | It is written again, unless another file in the directory has its test |
| Removes or renames the definition | The directory stays, and `rdk apply` says so (`orphaned-browser-tests`) |

Nothing here can be out of date as a Go test can, since what rdk writes beside the tests is the same for every definition.

### The first test

It opens `/` and checks four things: the answer is 200, nothing throws, every document, script and style loads, and the page shows some text. A page made only of pictures
fails, so its owner edits the test. It also fails if the page asks for an address that is [not allowed](#the-container).

### What a test can ask for

`rdk.ts` has all that `@playwright/test` has, and three fixtures more:

- `environment` has the `name` and the `type`.
- `problems()` waits until the page is quiet, for five seconds at most, and lists what went wrong until then.
- `login` says that the test logs in, and has the `address` of the login pages. See [below](#logging-in).

## The container

| | The tests | The relay |
| --- | --- | --- |
| Image | Microsoft's Playwright image, by its hash | The same, so that only one is downloaded |
| Network | None | The only one, and nothing reaches it from outside |
| Files | The tests, Playwright and rdk's files, read-only | `relay.mjs`, read-only |
| Rights | Not root, no capabilities, no new privileges, 2 GB, 1,024 processes | The same, with 256 MB and 64 processes |
| Credentials | None of AWS or GitHub. The access token, if there is a login | None |

A socket in a volume in memory joins the two. Chromium cannot use a proxy at a socket, so `inside.mjs` listens at `127.0.0.1:3128` in the container of the tests, and passes what comes to the socket.

- **The relay passes only encrypted connections,** and only if the host and the port are on its list. It answers 403 to all others, and to requests without encryption. It names each in its log, once, and the script
  repeats that: `refused: tracker.example:443, which is neither the site nor in settings_allowed_addresses of its app`.
- **The list** is the site, and `settings_allowed_addresses` of the app whose bucket the CDN serves, for the environment's type. A site with other files, or whose app has no settings, gets the site alone.
- **A file whose name starts with a dot is left out,** as it could hold a secret. A link stops the run.
- **Chromium's own sandbox is off,** as it needs rights that the container takes away.

## The script

`browser-tests.sh <environment> [--outputs <file>] [--deployment <host>/<owner>/<repository>] [--screenshots]`

It shares its arguments and how it finds the addresses with `deploy-tests.sh` (`tests-lib.sh`), and the container with `typescript.sh` (`packages-lib.sh`). It waits up to two minutes for the site to answer. Any
answer below 500 counts, as the tests say whether it is the right one.

| How the tests end | What the script does |
| --- | --- |
| One fails twice | Fails, and names it |
| One fails, and passes the second time | Goes on, with a warning |
| All are skipped, or there are none | Fails, but not in production |
| They do not run to their end | Fails |

What the container prints is no command for GitHub, and has no control characters. A name of a test is cleaned before the script says it.

`--screenshots` keeps a picture of each failure in `.rdk/browser-tests/<name>/`. The pipeline refuses it. There is never a trace, a report or an artifact of the tests.

## The pipeline

```text
apply (dev, stage) -> deploy-tests  -> apply-production -> deploy-tests-production
                   -> browser-tests ->                  -> browser-tests-production
```

- **Without a definition both new jobs are skipped,** and production does not wait for them.
- **The apply job saves one output of Terraform's** (`rdk_browser_tests`): for each definition the address of its site, and with a login its role and how to log in. The tests' job gets that as an artifact.
- **The jobs may read the repository, and ask for a token for AWS** (`id-token: write`), in the GitHub environment `rdk-tests-<environment>`. That is for tests that log in. A job has to say it before it runs, so it is there without a login too.
  Each has 30 minutes for one environment.
- **Go is set up only if there is a login.**
- **`ts-lint` and `ts-vuln` cover the tests** and Playwright's lock file, also in a project without a `typescript` app.

## Versions

`scripts/update-versions.sh playwright` raises the package, its lock file and the image together, once the package is 7 days old. A test holds the package and the image to one version.

## Logging in

```yaml
connections:
  site: [{}]
  people: [{ test_login: browser }]
```

- **One login for each definition** (`connection-multiple-entries`, or `connection-key-collision` for two pools), as whoever logs in gets the same token. A login without a site is refused (`connection-missing`), and so are `apps` of the pool
  (`connection-apps-refused`).
- **The definition gets a role,** by the module of `deploy-tests`, which is in this one as `role/`. It trusts the same jobs of the pipeline, and may add, list and delete the secrets of the test logins of that pool. Without a login there is no role.
- **For a pool of the project's own the boundary has had that leave since DD-49.** [Another project's](#another-projects-login) needs more.

### What happens in a run

1. The script builds the program in `rdk-managed/browser-login/`. Nothing has credentials yet.
2. For each definition it puts the tests in their place, waits for the site and starts the relay.
3. In a process of its own it gets the credentials of the definition's role, and runs the program with them. That makes a secret, gets a token with it and deletes it (DD-49), and prints the token for the script alone. The process
   ends, and the credentials with it. On a laptop it uses the AWS login that is active.
4. The script masks the token for GitHub, and starts the container of the tests. It names the variable of the token and not its value, so no list of processes has it.
5. `inside.mjs` takes the token out of its variables before it starts Playwright.

| Who has it | AWS credentials | GitHub's token for AWS | The access token |
| --- | --- | --- | --- |
| The script | For step 3 only | Uses it in step 3 only, and keeps it from the variables of all that it starts | Yes |
| The program that gets the token | Yes | No | Yes |
| The container of the tests | No | No | Yes |
| The relay | No | No | No |

**The time.** The token is good for 15 minutes. All that can take long comes before it, and Playwright stops after 10 minutes. A login takes some seconds, or up to 11 minutes if it has to wait for another run with the same test login. So each
definition had best have a test login of its own.

### The stand-in for the login pages

`inside.mjs` looks at the host that Chromium asks for. It passes all to the relay but the host of the login, which `login.mjs` answers. The relay's list never has that host, though the app's `settings_allowed_addresses` has to.

| | What it does |
| --- | --- |
| `/oauth2/authorize` | Wants `client_id`, an https `redirect_uri`, `response_type=code` and PKCE with S256. Goes back at once with a code and the app's `state`, or with an error as Cognito's. `prompt=none` gets `login_required`, as no login is kept |
| `/oauth2/token` | Takes a code once, within 5 minutes, with the same `client_id` and `redirect_uri` and the verifier. Or a refresh token, which is changed for a new one, and is good for 60 seconds more |
| `/oauth2/revoke` | Ends all refresh tokens of that login |
| `/logout` | Goes to the `logout_uri` |

- **The app gets** the real access token, a refresh token, and an ID token if it asked for `openid`. `expires_in` is what is left of the real token's time, so a refresh gives no more time.
- **The ID token** has `iss`, `sub`, `aud` (the app's own ID), `iat`, `exp`, `auth_time` and the app's `nonce`. It has no name or email address. Its header is as Cognito's, with `alg` RS256 and a `kid`, as login libraries refuse another. The signature is made up and proves nothing: it is random, and as long as a real one. The `kid` is `made-up-by-rdk`, which no pool has, and nothing answers for the pool's keys (JWKS), so an app that checks the signature refuses the token.
- **CORS is as Cognito has it:** any site for the token and for revoking, with or without cookies, and none for the pages. AWS documents that for the token. The rest was seen in a real pool on 2026-12-31.
- **The certificate** is made in the container, for each run, in a few lines of code, as Node can sign and has no function for certificates. Chromium trusts it by the hash of its key (`--ignore-certificate-errors-spki-list`), and nothing else
  does. A test's own `request` is not Chromium, so it cannot ask the stand-in.
- **The log says what it refused,** and why.

### What a test does

- It asks for the fixture `login`. Where the pool has no test logins (`off`, as in production by default) the test is skipped with that reason, and the others run.
- Nothing gives a test the token. The page has it, so a test can read it there, and should not.

### What comes out

The script takes the token out of the log of the container, the results, the names of the tests and what the relay says. It takes out its last part, the signature, alone too: without that the rest is worth nothing. That is for accidents. Code
that means to can write the token in another form.

## What was tested

- The script with the real image and browser, against sites on the same computer. A good page passed. An empty one, one with an exception, one whose script is missing, and one that calls an address that is not allowed all failed, each with its reason.
- What tests in the container can do: another host was refused for a page, for a websocket and for Playwright's own requests, and there was no other way out. They saw no variable, file or user of the computer.
- **Logging in,** with the real image, a small app that uses a code and PKCE, an API on another host, and the real program that gets the token from a Cognito of the test's own. The app logged in, got new tokens and logged out. The test that
  rdk writes passed once its line was taken out. An API without the right CORS answer made it fail. A wrong state, a missing or wrong PKCE value, a code used twice and one of another app were refused.
- **The token in the output:** in the console, in a page's text, in a failed assertion, in a failed request, in the reason for a skip and in the name of a test. It was taken out of all of them.
- The same script with stand-ins for `docker`, `curl`, `aws` and `go`: each way that tests can end, the options of both containers, the wait, who gets which credentials, and every way that a login can fail.
- The jobs, for every way that those before them can end.
- **Another project's login:** one project shared a login and published it with the pipeline's own scripts, against stand-ins for Cognito and SSM, and the module of the other read it. The policy of the tests' role then had that pool. The
  other's plan stopped before the login was there, and after it was gone. The tag came and went, and the pool stayed. 21 values that are no such login were refused, each without showing it.
- **The boundary's rules,** as a program of rdk's reads them: a project that the tag names gets in. One that it does not name, one whose name is a part of another's, another environment and any other action do not.

### In AWS

On 31 December 2026, in the Sandbox account, with two projects in dev and prod: one with a pool and an API, and one with a site and its browser tests. The real deploy roles made and removed everything, and the next plans were empty. Two
stand-ins remained, as GitHub was not used: a small server ran `browser-tests.sh` in the place of GitHub's runner, and it gave the script the credentials of the real role of the tests.

- **The site:** a good one passed. A blank page, a missing script and a call to an address that is not allowed each made the script fail, with the reason. From the container and its browser, the server's metadata and other hosts were out of reach.
- **Logging in:** the app logged in with the pool of the other project, and its API took the token. The API refused a token without the scope, and one of another environment. No token or credential was in the output. After each run, the test login
  had one secret, the one that nobody knows. Of two runs at once, one waited. Where test logins are off, those tests were skipped and the others ran.
- **A run with a login took about 90 seconds,** with the downloads.
- **CORS:** Cognito names the site that asks, whichever it is, and allows cookies. The stand-in had said `*`, which fails an app that sends cookies, so it was changed to do as Cognito does.
- **Who may use a login:** the plan of the project with the site stopped before the pool named it, and again after. Naming, changing and removing a project changed the tag and not the pool. When the tag no longer had the project, access was gone within
  3 seconds. A name that is only part of a named one got nothing.
- **The boundary alone** held the role of the tests to that: with a policy that allowed all of Cognito, it still could not use a pool of another environment, or do anything but handle secrets. No other project's or environment's role could put the tag on the
  pool.

**Not tested:** a run in GitHub, new deploy roles in the place of older ones, Podman, macOS, and an ARM computer.

**What no test of this kind can show:** Cognito's own pages, passkeys, whether the pool has the app's return addresses, and an app that checks the signature of its ID token.

## Another project's login

```yaml
# in acme-core, which has the pool
kind: user-pool
name: people
test_logins:
  web: { description: The tests of the web app, scopes: [api], used_by_projects: [acme-web] }
---
kind: published-addresses
name: entry-points
addresses:
  login: { target: people }
```

```yaml
# in acme-web
kind: external-user-pool
name: people
project: acme-core
address: login
---
kind: browser-tests
name: pages
connections:
  site: [{}]
  people: [{ test_login: web }]
```

### The project with the pool

- **A tag on the pool names the projects:** `rdk:test-logins-for`, with `/acme-admin/acme-web/`. It has those of all test logins of the pool, sorted. A slash on both sides keeps `web` from matching `acme-web`. Where test logins are off there is no tag.
- **A tag has at most 256 characters,** which is 12 projects with names as long as can be. More are refused (`list-too-long`).
- **A change of the tag changes the pool in place.** It is never replaced.
- **The published value** is `<login>-test-login` of the address, such as `/published/dev/acme-core/login/web-test-login`. It is JSON with `pool_id`, `client_id` and `login_url`, or `off`. One text cannot be half changed. Test logins without
  `used_by_projects` are not published.
- **`used_by_projects` in a pool that nothing publishes is refused** (`pool-test-login-unpublished`). Both are in the one repository, so it is a mistake and not a matter of the order. So is this project's own name (`pool-test-login-own-project`).

### The project with the tests

- **The module looks up the logins that connections use,** and no others. A definition that nothing connects to stops no plan.
- **The plan stops if one is not there,** and names it. It also stops unless the pool is one of this Region and the address is `https` and a host, with nothing after it: Cognito's own there, or a domain name of that project's own. Nothing else may be in the value. The message names the parameter and never shows the value.
- **The role** gets the three actions for secrets on that pool. The account in the ARN is always this one.
- **From there all is as for a pool of its own:** the same variable, program, stand-in and first test. The first test does not list the scopes, as only the other project knows them.
- **Two definitions for the same address of the same project are refused** (`external-api-duplicate`), and so is the project itself (`external-own-project`).

### The roles

The permissions boundary lets a role add, list and delete the secrets of apps in a pool with the same `rdk:environment` whose tag names the project: `StringLike` with `*/${Project}/*`.

- **Both have to agree.** The boundary needs the tag of the other project, and the role's own policy names that one pool.
- **The apply role can tag only its own project's pools,** so a project can open its own to others, and never another's to itself.
- **AWS cannot limit it to one app.** The other project can make a token of every test login of the pool. It cannot get into a person's login, as the apps that people use have no secret, and can get none.
- **`RolesVersion` is 26.** Every account is bootstrapped again, also where nobody uses this: all repositories have the same template and the same number, so rdk cannot tell them apart. The boundary's own part goes from 3,683 to 4,095 of 6,144 characters.

### What can go wrong

- **The other project does not name this one, but names another.** The parameter is there, so the plan passes. AWS refuses the first secret, and the log says what the other project has to do.
- **Both projects' tests use the login at once.** One waits for the other, for up to 7 minutes.
- **The other project replaces its pool.** The tests here fail until the next deployment, which reads the new one.

## Left for later

See the [backlog](../../backlog.md#b40-tests-in-a-browser-what-is-left).
