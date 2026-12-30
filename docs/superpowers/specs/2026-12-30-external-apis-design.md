# R16: calling another project's API (DD-48)

**Status:** approved on 30 December 2026, and built. **Nothing here has run in AWS yet:** see
[the live test](#the-live-test). It builds on the `http-api` kind (DD-39), its login tokens (DD-46), published addresses (DD-43) and the
tests of what was deployed (DD-45).

| Part | What it adds |
| --- | --- |
| 1 | `GET /openapi.json` on every API, its file in the repository, the deploy role's permission, and `where` |
| 2 | `external-api`, `rdk fetch`, the check on pull requests, and tests against the API that is deployed |

A function, the tests after a deploy, or custom Terraform can call named routes of an API that another project publishes. AWS refuses every other route, and test can't reach prod.

## What you write

```yaml
kind: external-api
name: core
description: Where received mail goes
project: mail-core
address: api        # the name that mail-core publishes it under
openapi: https://github.com/acme/mail-core/blob/main/rdk-managed/openapi/api.json
```

A function connects to it as it does to an API of its own project:

```yaml
connections:
  core: [{ calls: [prepareMessage, commitMessage], where: { type: email } }]
```

The function gets `CORE_URL` and permission for those calls. It signs its own requests, as it does today for an API of its own project. A ready-made client isn't part of this.

## Every API publishes its document

Every `http-api` gets one more route, `GET /openapi.json`, which rdk adds and answers. You write nothing for it.

- **Anyone can read it, without signing in.** A client's developer may have no AWS access at all. Every other call still needs a role or a login.
- **It is redacted.** Every `x-*` key is removed, so it doesn't name your functions or user pools. Descriptions and examples stay in, so don't put secrets in them.
- **It is standard OpenAPI.** A call that takes any method is written out once for each method, with an `operationId` for each, such as `otherGet` and `otherPost`. The one thing left that isn't standard is AWS's `{path+}`, for a variable that takes the rest of a path. OpenAPI has no form for that. A link (`links`) to a call that takes any method is refused, as it could mean any of them.
- **It has its own request limit**, 1 a second with bursts of 10, so that a flood of requests for it can't use up the API's own limit.
- **No new function is made.** rdk's own code answers it in the function that has the document's first call, before any of your code runs.
- **The path is reserved.** `rdk apply` refuses a document that has its own call there.

## Getting the document into your repo

`openapi` in the definition is the document's address, and rdk keeps a copy in your repo. `rdk apply` works offline from the copy. The address can be:

- **A file in a GitHub repo.** In the server's repo, `rdk apply` writes the redacted document to `rdk-managed/openapi/<api>.json`. A private repo works if your own GitHub login can read it.
- **The API's own `/openapi.json`**, or any other `https` address.

**One address for each type of environment** is possible, in the form that a function's variables already have: `{ default: …, prod: … }`. A call you name must then be the same in all of them, or `rdk apply` stops and says how they differ. If one of them has other calls that the rest don't, those are blocked everywhere.

**`rdk fetch` updates the copies:** all of them, or one with `rdk fetch core`. The command is general, so a later kind that needs a file from elsewhere can use it too. It checks each document before saving it, and always formats it the same way, so a pull request shows only real changes.

**The copies are in `rdk-fetched/`,** such as `rdk-fetched/core/openapi.json`. rdk writes them and you don't edit them. They aren't in `rdk-managed/`, because `rdk apply` rewrites that each time, and only `rdk fetch` changes these.

## Checking that the copy is the latest

| When | Compared with | A call you named has changed or gone | Anything else has changed |
| --- | --- | --- | --- |
| On each pull request | The address in the definition | Fails | A warning, which says to run `rdk fetch` |
| In the tests after a deploy | That environment's live API | Fails, and holds back prod | A warning |

**Both checks download the document and compare its content**, formatted the same way first. They don't rely on an ETag or on the document's own `info.version`. An ETag says that something changed but not what, and a version number is only right if someone remembered to raise it. The message shows both version numbers, to help a person.

If the pipeline can't read the address, such as a file in another private repo, the pull request gets a warning that it wasn't checked.

An API that rdk didn't make, such as one of a project without rdk, needs a document in its own repo, written by hand.

## Which calls are allowed

The role gets only the calls you name. This is the code that `http-api` connections already use, including the denials that stop AWS's `*` from matching more than one part of a path.

**The API's owner decides through `security`:**

| The call asks for | Result |
| --- | --- |
| A signed request | The role gets the call |
| A login token | `rdk apply` refuses the connection, because a function has no login |
| Nothing | `rdk apply` refuses the connection: there is no permission to give |
| Several schemes, or one that rdk does not know | `rdk apply` refuses the connection |

**`where` fixes a part of the path.** With `where: { type: email }`, a call to `/sys/v1/types/{type}/…` is allowed only for `/sys/v1/types/email/…`.

- It works for `http-api` connections too.
- Every call in the connection must have that variable. Otherwise a call would look narrowed when it isn't.
- It can't fix a `{path+}` variable, which takes any number of parts.

## Keeping test away from prod

- **The address comes from the environment with the same name.** You can't choose another. Only test's deploy role can write a project's addresses for test, and an `http-api` publishes its own.
- **The deploy checks the address.** It must be one exact API, in this account and Region, with no wildcard. If the URL is one of AWS's own, it must be for the same API as the ARN. A custom domain name is accepted as it is.
- **What this can't catch:** a repo without rdk publishing prod's address in test's place. Its own review has to.

## When the API isn't there

The client's plan fails, names what it looked for, and changes nothing. So the server has to be deployed first, **in every environment that the client has**, because a pull request plans them all.

- `external-addresses` still only warns, for services that depend on each other.
- Two projects that call each other can't both start with their connections. Deploy one without its connection first.
- If a published address is removed later, the client's next deploy stops.

## Tests after a deploy

`deploy-tests` can connect to an `external-api`. rdk writes the same first tests for each call as for your own API, plus one test that compares the live document with your saved copy:

| What it finds | Result |
| --- | --- |
| A call you named has changed or gone | The test fails. After a dev or stage deploy, that holds back prod |
| Only descriptions or examples of it changed | A warning |
| Other calls changed | A warning |
| The API has no `/openapi.json` | A warning |

To run these tests from a laptop, your own AWS login has to be allowed to make the calls. Without that, leave them to the pipeline.

## What changes in the deploy roles

**The deploy role gets permission to make open routes, and AWS can't limit that to `/openapi.json`.** AWS's list of conditions has one for a route's type of login, and none for its path. So this is what still keeps the other routes closed:

- `rdk apply` refuses a call with no `security`, as it does today.
- rdk's API module makes only that one route open, and stops the plan for any other.
- A project's own Terraform could open a route without an administrator's approval. Today it needs one. The review of the pull request is then the only check.

It needs `RolesVersion` 14 and another `bootstrap.sh` in each environment. The apply role's inline policies go
from 7,399 to 7,406 of 10,240 characters. `CUSTOM` is still refused.

## Limits

- **One AWS account:** both projects have to be in the same one, as for published addresses.
- **API types:** only HTTP APIs with the `$default` stage.

## What stays a risk

- Any rdk project in the account can give itself a call to an API that takes signed requests. Only that project's own pull request shows it.
- A call that the API adds after you fetched the copy might be reachable, if its path fits one you named. The checks above warn about it.
- Anyone who finds an API's address can see what calls it has, though not make them.

## How part 1 is built

| What | How |
| --- | --- |
| The document | `internal/openapi/publish.go` makes it once. The function has a copy beside its generated code, and `rdk-managed/openapi/<api>.json` has the same bytes. The keys are in the order of the alphabet |
| `x-` keys | Taken out where OpenAPI has extensions, in any case. A name of the user's that begins with `x-`, as in `properties` or `examples`, stays. A `$ref` into an `x-` key is refused |
| Security | `{ type: http, scheme: aws4-hmac-sha256 }` for roles, and `{ type: http, scheme: bearer }` for logins, with the scope in the call's `security` |
| A call with any method | `GET`, `PUT`, `POST`, `DELETE`, `OPTIONS`, `HEAD` and `PATCH`, but for those with a call of their own. `GET` and `HEAD` have no `requestBody`. An `operationId` that is there already is refused (`api-document-name`) |
| The route | A resource of its own in the module, with `NONE`. The module's other routes still stop the plan if one is open, or if one has this path |
| The function | The one with the first call as the file has them. rdk's code answers before it looks for a caller. The project's `New` has run when the function started, as for every request |
| A call of the project's there | `GET /openapi.json`, or any method on that path, is refused (`api-path-reserved`). Other methods are fine, and so is `/{rest+}` |
| How many calls | 299, as AWS takes 300 routes for an API |
| `where` | A variable that a call does not have, or `{path+}`, is refused (`connection-where-variable`). So is a value that no request for the call can have, or that AWS's patterns cannot hold to that value (`connection-calls-overlap`) |
| Tests of what was deployed | The first tests of a call with `where` send its value, and the client fills it in if it is empty |

## How part 2 is built

| What | How |
| --- | --- |
| The kind | `internal/kind/externalapi`. The calls, the denials, `where` and the messages are `httpapi.API`, which both kinds use. It has one copy of the document for each type of environment, or one |
| What a copy is | The document without `x-` keys, in JSON, with its keys in the order of the alphabet. So one with rdk's own keys becomes what that API would publish |
| Reading the address | The module `addresslookup`, which `external-addresses` uses too. The checks are preconditions of the module's outputs, so a removed definition has none, and `terraform destroy` skips them |
| The url | `https`, a name in small letters, and nothing after it: no port, path or slash. At most 253 characters |
| `rdk fetch` | `internal/fetch`. Four files at a time, 30 seconds and 2 MiB for each, and five redirects at most, each to `https`. It asks `gh` first for an address on github.com (`/blob/`, `/raw/`, `raw.githubusercontent.com`), and then `raw.githubusercontent.com` without a login |
| Names of branches | One with a `/` cannot be told from a directory. `refs/heads/<name>` and `refs/tags/<name>` work |
| Deleting copies | Files in `rdk-fetched/<name>/` that no definition wants. With names, only those of these names. A file at the top of `rdk-fetched/`, or that starts with a dot, is left |
| What a change is | `internal/openapi/apidiff`: the method, the path, `security`, the parameters, the body, the answers, and every schema that they reach. Text for people does not count, nor `deprecated`, `tags`, `externalDocs`, `links`, `servers` and `x-` keys, nor the order of a list that has none |
| A document that rdk cannot use any more | It is compared as it is. If the calls that are named are the same, it is a warning |
| The check on a pull request | `check.sh`, after it has compared the generated files. It runs the version of rdk that the manifest names, so a development build is not checked. `environments.json` lists the definitions that want something |
| The test after a deploy | `rdk-managed/deploytest` gets the document, and `rdk-managed/apidiff` compares it. The copies are embedded, one for each type of environment. An API that answers with an error, or not at all, is a warning |

## The live test

<<<<<<< HEAD
Planned, and not run yet, before this is marked ready: two projects with `dev` and `prod`, in an account for tests.
=======
It ran on 2026-12-30 in an account for tests, with two projects that each had `dev` and `prod`: a server and a client. The real deploy roles made
and deleted everything. It was not through GitHub Actions, and the state was local. It showed that:
>>>>>>> claude/project-thread-mwcdxz

- `dev`'s roles, the function's and the tests', get an answer from `dev`'s API. They are refused by every call of `prod`'s API, by the calls that weren't named, and by another
  `type`. The same holds for `prod`.
- `/openapi.json` answers without signing in, with the same bytes as the file in the repository. Every other route refuses a request that isn't signed.
- Of 337 requests for the document in 9 seconds, 20 were answered and 317 got 429. The 12 signed calls to another route meanwhile were all answered.
- An API that was there already gets the route in one apply, which changes only the stage and the function beside it. A new API gets it in its first apply. The pipeline stops before that
  if the roles are of version 13.
- The apply role makes and deletes an open route on its own API. It is refused `CUSTOM`, and any route on `prod`'s API or on another project's.
- A client's plan and apply stop while the server isn't published, and name the two parameters. The plan stops too once the server has gone, and the client can still be removed.
- When a call that the client names changed, `rdk fetch --check` and the client's tests failed, and named only that call. Another call that changed was a warning. They passed again after `rdk fetch` and
  `rdk apply`.

<<<<<<< HEAD
- `dev`'s role gets an answer from `dev`'s API.
- The same role is refused by `prod`'s API, by a call that wasn't named, and by another `type`.
- `/openapi.json` answers without signing in, and every other route still refuses that. A flood of requests for it doesn't slow the other calls. A changed call fails the client's tests.
- A missing API stops the plan. The definition can still be removed, and the project destroyed.
- `rdk fetch` reads a file in a private repository through `gh`, and the check on a pull request says that it was not compared.
- The real deploy roles make and delete everything.
=======
`rdk fetch` also read a file through `gh`, in a public repository.

Not tested: a file in a private repository, the check in a real pull request, and a deployment through GitHub Actions.
>>>>>>> claude/project-thread-mwcdxz

## Left for later

A ready-made client, typed answers, calls with a login token, projects in different accounts, a list of allowed callers kept by the API's owner, and different `where` values in one connection.
