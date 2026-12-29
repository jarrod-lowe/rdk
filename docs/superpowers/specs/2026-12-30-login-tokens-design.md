# R11: login tokens on the HTTP API (DD-46)

**Status:** approved on 30 December 2026, and built. [The live test](#the-live-test) in AWS is still to come. It builds on the `http-api` kind (DD-39), the `user-pool` kind (DD-42) and a function's `limits` (DD-37).

A call in an `http-api` can ask for a login token from the project's own user pool, with one named scope. AWS refuses anything else before any code runs, and the function is told whose token it is.

## The OpenAPI document

```yaml
paths:
  /v1/notes:
    get:
      operationId: listNotes
      x-rdk-function: notes
      security: [{ login: [api] }]      # one scope, by its name in the pool
      responses: { "200": { description: The notes } }
components:
  securitySchemes:
    login:
      type: http
      scheme: bearer
      x-rdk-auth: token
      x-rdk-user-pool: people           # a kind: user-pool in this project
```

- **The scope has its name in the pool.** In a real token it is `<project>/api`. rdk works that out, and the issuer and the IDs of the apps in each environment.
- **The API's own definition does not change.**
- **One API can have calls for logins and calls for roles side by side**, for different functions.

## What `rdk apply` refuses

| Refused | Why | Code |
| --- | --- | --- |
| A call with a login token and no scope | AWS would let in ID tokens too | `api-call-token` |
| Two scopes or more for one call | AWS lets in a token with any one of them, and OpenAPI means all | `api-call-token` |
| Two pools in one API | Nobody needs it yet, and it keeps clear whose `sub` it is | `api-call-token` |
| A pool that is not in the project | The deployment would fail | `api-user-pool-unknown` |
| A scope that is not in the pool | Everyone would be refused | `pool-scope-unknown` |
| A scope that no app of the pool may ask for | Nobody could make the call | `api-scope-no-client` |
| One function with calls for logins and calls for roles | A function has one kind of caller. Two functions can share code | `function-callers-mixed` |
| `limits` from `caller.role` where the calls take tokens, or from `token.…` where roles make them | The caller never has the value | `limit-input-mismatch` |
| A connection that names a call for logins | A function, and the tests of a `deploy-tests` (DD-45), sign with a role, and have no login token | `connection-call-token` |

An `x-rdk-…` key beside a `$ref` in a security scheme is refused as well, as OpenAPI ignores what is beside a `$ref`.

## What AWS checks

There is one JWT authorizer, for the pool. Each call for logins names it, with its scope.

| Check | Where it comes from |
| --- | --- |
| The signature | The pool's keys, which AWS fetches |
| The issuer | The pool module's `issuer`. Nothing builds it by hand |
| The app | Any client of the pool |
| Not expired | The token |
| The scope | The pool module's `scopes` |

| What comes | The answer |
| --- | --- |
| No token, one that has expired, or one of another pool or environment | 401 |
| An ID token | Refused, as it has no scope |
| An access token without the scope | 403 |

**rdk's code in the function checks again:** that it is an access token, that it has the call's scope, and that it has an issuer and a `sub`. So a route that lost its check still answers 403. The full name of the scope is in the generated code, as it is the same in every environment.

**The module fails closed.** A route has `AWS_IAM` and no pool or scope, or `JWT` with a pool and exactly one scope. A pool has an `https` issuer and at least one client. Anything else is a fault in rdk, and stops the plan.

**The order of changes.** AWS refuses to delete an authorizer or an integration that a route still uses. So the routes change first (`create_before_destroy`). A test takes the module through each change with a made-up API Gateway that refuses as AWS does.

## What the function gets

`request.Caller` is a login, with a type of its own (`httpapi.Login`). So code for a role's name does not compile there.

| Field | What it is |
| --- | --- |
| `Issuer` and `Subject` | Who it is. Only the two together are an identity |
| `Client` | The ID of the app that the person logged in to |
| `LoggedInAt` | When the person last really logged in. Renewing a token does not change it. It is the zero time if the token does not say, which counts as too long ago |

- There is no user name and no email address.
- `limits` can use `token.sub`, `token.iss` and other claims.
- A call for any path (`{path+}`) gets AWS's request as it came. `httpapi.LoginOf` gives the same login for it.

## The log

It gains `sub` and `client`, kept as long as the rest, which is 30 days by default. They are empty for a role's calls. The token is never in the log, nor is the reason for a refusal, which only the caller sees.

## Permissions

- The deploy role may make routes with `JWT` as well as with `AWS_IAM`. That is one more word, so the inline policies go from 9,626 to 9,634 of 10,240 characters.
- **AWS cannot check a route's scope or issuer there.** rdk's own APIs always have the right ones. Terraform of a project's own could make a route for tokens with no scope, and that is its author's to get right, as DD-39 decided for open routes.
- An open route still needs an administrator's approval. (Not since [DD-48](2026-12-30-external-apis-design.md).)
- `RolesVersion` is 12, so each environment needs a new bootstrap.

## Limits to know about

- **Signing out is not instant.** A token works until it expires, which is up to 15 minutes.
- **The 401 and 403 are AWS's own**, with its own short body. An app should go by the status.
- **The first call after a quiet time can be slower**, as AWS fetches the pool's keys. The live test measures it.
- **A new name for a scope locks people out** until the apps ask for the new one.

## The live test

Planned, and not run yet: a project of its own, `dev` and `prod`, in an account for tests.

1. The authorizer works with the pool's newer form of issuer.
2. A real login gets in, and the function has the right person and the time of the login.
3. Refused: no token, an expired one, an ID token, one without the scope, and `dev`'s token on `prod`.
4. A function with `limits` reaches only the person's own rows and files.
5. A copy of the real deploy role makes, changes and deletes all of it, and is still refused an open route. (Since [DD-48](2026-12-30-external-apis-design.md) it may make one.)
6. A call goes from a role to a login and back, and each next plan is empty.

## Left for later

Tokens from another repository's pool or from another provider, a separate kind of token for scripts and assistants, the test login (an app more in the pool, which this then accepts by itself), and more than one scope for a call.
