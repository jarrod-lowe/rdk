# Web apps in TypeScript

**Status:** approved on 30 December 2026 (DD-52), and built in two parts. The first is the kind, its checks and its build. The second
[shows the app while you work](#while-you-work). It was not tried in AWS, which was agreed: see [What was tested](#what-was-tested).

`kind: typescript` compiles a static web app once, from exactly the packages in its lock file. The code of a package runs only in a container with
no network, no tokens, and no way to change your files. `2026-12-30-publish-design.md` has how it is published (DD-59).

## The definition

```yaml
kind: typescript
name: web
description: The web app
new_packages:            # rarely needed
  - package: react@19.2.9
    reason: Fixes a security hole
```

`new_packages` allows a version that is less than 7 days old. It has to be exact, and to have a reason. Once the version is old enough, or is not used,
`ts-vuln` says that its line can go.

The kind makes no Terraform and no permission. A project with only this kind and environments is a whole project.

## The files

| | Whose | What |
| --- | --- | --- |
| `typescript/web/index.html`, `src/`, `public/` | The user's | The app. rdk writes one that works, with a test and no packages |
| `typescript/web/package.json`, `pnpm-lock.yaml` | The user's | Only the app's own packages |
| `typescript/web/tsconfig.json` | The user's | For the editor. It points at rdk's settings, and no check reads it |
| `rdk-managed/typescript/` | rdk's | The packages that rdk brings (Vite, Vitest, a simulated page) with their lock file, and the settings of all the tools |

rdk writes the app's directory once and as a whole. It does not bring back one file that was deleted. If the definition goes, the directory stays, and
`rdk apply` says so (`orphaned-typescript`).

`src/service-worker.ts`, if it is there, becomes `/service-worker.js`: one file, and always that name, as a browser looks for it there. All other scripts and
styles have a hash in their names, so a browser can keep them.

## The box

`packages-lib.sh` has these steps, and both the pipeline and a laptop use it.

1. **The lock file is checked.** `pnpm-lock.awk` accepts only the lines that pnpm writes for an exact version from the npm registry with a hash. Then pnpm makes the
   file again from `package.json` and the registry, keeps the versions, and refuses those that are too new. The result has to be the same file. So a package under
   another's name and a changed hash are found too.
2. **The packages are downloaded, and nothing runs.** pnpm works in an empty directory with rdk's settings, and gets none of the person's variables or
   settings. A project's own `.npmrc`, `pnpm-workspace.yaml` or `.pnpmfile` is an error, as are the parts of `package.json` that change where a
   package comes from, and a package there that is anything but versions from the npm registry.
3. **The tests, and the build, each run in a container of their own.** It has:
   - no network, no privileges and no way to get any, and a user that is not root;
   - no variables from outside, not even those for a proxy, which can have a password;
   - a copy of `src/`, `public/`, `index.html`, `package.json` and the packages, which cannot be written to. A file with a secret beside them is not in it;
   - 2 GB of memory, 1,024 processes, and 50 MB for one file.
4. **The result is copied out once the container has gone.** Only plain files and directories are, with ordinary names, and at most 5,000 files and
   200 MB. A link stops the build, as it could lead to a file of the computer.

In GitHub, what a package prints cannot give the runner commands, as with the tests of what was deployed (DD-45).

On a laptop the copies are in `~/.cache/rdk/typescript`, and not in `/tmp`, since Colima shares only the home directory with its containers. Docker is used
if it answers, and else Podman. If neither does, the message says what to start.

The image is Node's official one on Docker Hub, by its hash. The name is written in full, as Podman has no default registry.

## While you work

`typescript.sh dev web` shows the app in a browser, and the page follows the changes.

```text
browser -> 127.0.0.1:5173 -> relay container -> socket in a volume -> Vite's container
```

- **Vite is in the box as for a build:** no network, no privileges, no variables from outside, nothing that it can write to but its own memory.
- **It sees `src/` and `public/` as they are now,** and cannot write to them. It sees no other file of the project, such as `.env`. A link in them is followed
  inside the container, so it leads to nothing of the computer. If there is one at the start, the command stops, as a build does.
- **An app with settings has its `settings.sample.json` there too,** and no other file more. It is copied like `index.html`, whose marks it fills in (`2026-12-30-publish-design.md`).
- **`index.html` is copied** once a second if it changed. Many editors put a new file in the place of the old one, and a container goes on
  with the old one.
- **The relay has the only network,** a new one for each run, and the only port, which only 127.0.0.1 has. It is as closed as the other container otherwise. It has only
  `relay.mjs`, which passes bytes between its port and the socket, and takes at most 200 connections at once.
- **The socket is in a volume of 1 MB of memory** that Vite's container can write to and the relay cannot. If something puts a link, a file or another
  socket in its place, connections fail, or reach what else is in Vite's container.
- **Vite answers to `localhost` and to addresses,** and to no other name, so that a website cannot point its own name there. It allows no other origin to read the
  app, and its websocket needs a token that only its own page has.
- **The port is the first free one from 5173 to 5192.** So an app mostly has the same address, and several can run at once.
- **Ctrl-C, a closed terminal and an error** remove both containers, the volume and the network. Only `kill -9` does not.
- **A changed `package.json` or lock file needs a restart,** and so does another directory in the place of `src/`, as after a change of branch. The command says so.
- **In a virtual machine Vite looks for changes itself,** twice a second: on a Mac, on Windows, and with Docker Desktop. Colima tells containers of changes only with a
  setting whose default has changed between versions, and which has faults. For 500 files this took 1.5% of one processor on Linux. It takes
  more on a Mac, where each look goes through the virtual machine.

**This differs from the first plan,** which was an internal network of Docker's between the two, closed by Docker's mode `isolated`. A socket needs neither
version 28 of Docker nor another way for Podman, and leaves nothing to reach.

**What a bad package can still do** is what its page does in the browser. It is at `localhost`, so it can send out what is typed there, read the
cookies that other programs at `localhost` have set (a cookie has no port), and send requests to those, though not read the
answers unless they allow it. Log in to it only with accounts for tests.

On Linux with a Docker before version 28, somebody in the same network can reach a port of 127.0.0.1 in some cases. What they find is the app's own
source.

## The tools

| Tool | For | Where it runs |
| --- | --- | --- |
| pnpm | Getting packages | Outside the box, as it runs no package's code |
| TypeScript, oxlint with tsgolint, oxfmt | Types, rules and format | Outside the box, for the same reason |
| osv-scanner | Known vulnerabilities | Outside the box |
| Vite, Vitest, happy-dom | Building and testing | In the box: they run the app's code and that of packages |

The first five are in `tools.txt` with a hash for each of four platforms, like all tools. pnpm, TypeScript and tsgolint publish their programs as packages of the npm
registry, so their hashes come from there. TypeScript needs the directory of its library files beside it, so `install-tool.sh` can keep a directory.

`scripts/update-versions.sh` raises them all, with the lock file of the last row and the image, and takes no version that is less than 7 days old.

## The checks

- **`ts-lint`:** the format, the rules and the types. A comment that switches a rule off names the rule and has a reason after `--`. For TypeScript only
  `@ts-expect-error` is accepted, with a reason.
- **`ts-test`:** the tests, in the box. No test is a failure.
- **`ts-vuln`:** asks osv.dev about every package, which sends their names and versions and nothing else. It is in the weekly run too. A vulnerability that only
  the development has is a warning. `.osv-accept` accepts another until a day, with a reason. A malicious package always fails. If osv.dev does not answer,
  the check fails.

All three first check the lock file.

## The pipeline

```text
setup -> build            -> plan, apply -> apply-production
setup -> build-typescript ->
```

- **`build-typescript` builds every app once** in a run, and keeps the files as the artifact `rdk-typescript` for all environments.
- **It can read the repository and nothing else.** It has no AWS access, and neither reads nor saves a cache.
- **It is skipped if there is no definition.** A plan, a deployment and `rdk-checks` accept that only when the `setup` job says that there is none.
  A build that failed or was cancelled stops them.

## What it does not protect

- What the app does in a browser. A bad package that is published runs in the page.
- The editor, if it has extensions that run packages, and the project's own hooks. Both are outside the box.
- Against a fault in Docker, or in Linux.
- Against `innerHTML =`, which no linter that was tried reports.

## What was tested

- **By rdk's own CI, on every change:** the real tools, the npm registry, and a real container. A package was changed to do what a bad one would: look for tokens in the
  home directory, the variables and the other processes, write to the app and to the system, and reach the network. It found none of the tokens that
  the test had put there. The same was tried in Vite's
  container of `typescript.sh dev`, with the computer's own addresses, the gateway and the relay, and with other things in the place of the socket. Lock files that lie, links and huge files in the result, and a mistake for each rule are refused. Two builds give the
  same bytes.
- **By hand, on Linux:** the same with Podman 4.9 as root, and the scripts with bash 3.2 and the awk that macOS has.
- **Not in AWS,** as nothing of this is deployed.
- **On a Mac:** `scripts/try-typescript.sh` runs the same tests there. It had not been run on one when this was written.

The rest is in the [backlog](../../backlog.md#b41-web-apps-in-typescript-what-is-left).
