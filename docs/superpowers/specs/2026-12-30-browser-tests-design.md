# Tests of a site in a browser

**Status:** approved on 30 December 2026 (DD-63). It is built in three parts. [The first](#what-is-built) is there, and was not tried in AWS or in GitHub: see
[What was tested](#what-was-tested). It builds on the tests of a deployment (`2026-12-29-deploy-tests-design.md`) and on the container for npm
packages (`2026-12-30-typescript-design.md`).

After the pipeline has deployed an environment, it opens the site in a real browser and runs the project's own Playwright tests. If they fail in development or stage,
production is not deployed.

## What is built

| Part | What | |
| --- | --- | --- |
| 1 | The kind, the container, the job, and the test that opens the page | Built |
| 2 | Logging in, with a test login of a pool in the same project | Not yet |
| 3 | Another project's login, which needs a new version of the deploy roles | Not yet |

Everything below is part 1, but for [the last section](#logging-in).

## The definition

```yaml
kind: browser-tests
name: pages
description: Checks that the app opens after each deployment
connections:
  site: [{}]
```

- `connections` has to name one `cdn`, and nothing else (`connection-missing`, `connection-target-refused`). A second one is refused too
  (`connection-key-collision`), as `/` in a test is a page of the one site.
- The name has at most 32 small letters, digits and dashes, as it is a directory.
- Only this kind can connect to a `cdn`. What it gets is the address.
- A project can have several definitions. They run one after another in the same job, each in containers of its own.

## The files

| | Whose | What |
| --- | --- | --- |
| `rdk-managed/browser-tests/` | rdk's | Playwright's version and lock file, its settings, the relay, and `rdk.ts`, which tests import |
| `browser-tests/pages/opens.spec.ts` | The user's | The first test |

rdk writes the last once for each definition, and never changes it.

| What the user does | What happens |
| --- | --- |
| Deletes the file | It is written again, unless another file in the directory has its test |
| Removes or renames the definition | The directory stays, and `rdk apply` says so (`orphaned-browser-tests`) |

Nothing here can be out of date as a Go test can, since what rdk writes beside the tests is the same for every definition.

### The first test

It opens `/` and checks four things: the answer is 200, nothing throws, every document, script and style loads, and the page shows some text. A page made only of pictures
fails, so its owner edits the test. It also fails if the page asks for an address that is [not allowed](#the-container).

### What a test can ask for

`rdk.ts` has all that `@playwright/test` has, and two fixtures more:

- `environment` has the `name` and the `type`.
- `problems()` waits until the page is quiet, for five seconds at most, and lists what went wrong until then.

## The container

| | The tests | The relay |
| --- | --- | --- |
| Image | Microsoft's Playwright image, by its hash | The same, so that only one is downloaded |
| Network | None | The only one, and nothing reaches it from outside |
| Files | The tests, Playwright and rdk's files, read-only | `relay.mjs`, read-only |
| Rights | Not root, no capabilities, no new privileges, 2 GB, 1,024 processes | The same, with 256 MB and 64 processes |
| Credentials | None | None |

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
- **The apply job saves one output of Terraform's** (`rdk_browser_tests`): for each definition the address of its site. The tests' job gets that as an artifact.
- **The jobs may only read the repository.** They have no `id-token` and no GitHub environment, as there is no role to get. Each has 15 minutes for one environment.
- **`ts-lint` and `ts-vuln` cover the tests** and Playwright's lock file, also in a project without a `typescript` app.

## Versions

`scripts/update-versions.sh playwright` raises the package, its lock file and the image together, once the package is 7 days old. A test holds the package and the image to one version.

## What was tested

- The script with the real image and browser, against sites on the same computer. A good page passed. An empty one, one with an exception, one whose script is missing, and one that calls an address that is not allowed all failed, each with its reason.
- What tests in the container can do: another host was refused for a page, for a websocket and for Playwright's own requests, and there was no other way out. They saw no variable, file or user of the computer.
- The same script with stand-ins for `docker` and `curl`: each way that tests can end, the options of both containers, and the wait.
- The jobs, for every way that those before them can end.

**Not tested:** a site in AWS, a run in GitHub, Podman, macOS, and an ARM computer. The design has a live test in the Sandbox account, for all three parts.

## Logging in

Parts 2 and 3 are designed, and not built. rdk will stand in for Cognito's login pages inside the container, and give the app the real token of a test login (DD-49). Only that token, which lasts 15 minutes, will be in the
container. The app's own login code runs unchanged. Cognito's own pages, passkeys and the pool's list of return addresses will not be tested.

- **Part 2** adds a connection to a `user-pool` with `test_login`, a role for the tests, `id-token: write` and the GitHub environment `rdk-tests-<environment>` for the job, and a second first test, `logs-in.spec.ts`.
- **Part 3** adds `used_by_projects` to a test login, and a kind for the pool of another project. It raises `RolesVersion`.

## Left for later

See the [backlog](../../backlog.md#tests-in-a-browser-what-is-left).
