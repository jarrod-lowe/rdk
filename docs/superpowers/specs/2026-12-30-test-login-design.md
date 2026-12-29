# R16: a login for tests (DD-49)

**Status:** approved on 30 December 2026, and built. It was not tried in AWS yet: see [The live test](#the-live-test). It builds on the
`user-pool` kind (DD-42), the tests after a deployment (DD-45) and login tokens on the HTTP API (DD-46).

The tests after a deployment can call an API with a login token, though no person is there. The token comes from an app of its own in the
user pool. No secret that works is kept between runs, and in production the app does not exist unless a policy says so.

## The definitions

```yaml
kind: user-pool
name: people
test_logins:                        # new, and optional
  tester:
    description: The tests after a deployment
    scopes: [api]                   # all of the pool's if left out
---
kind: deploy-tests
name: smoke
connections:
  core: [{ calls: [startup] }]      # may now name a call that needs a login
  people: [{ test_login: tester }]  # new
---
kind: policy/user-pool
name: logins
defaults:
  allow_test_logins: { default: true, prod: false }   # the default policy
```

- **A pool can have several test logins.** Only `deploy-tests` can connect to one. A function cannot.
- **Only a policy can say `allow_test_logins`.** In a definition it would hold in every environment, production too.
- **Test logins are never published**, and are not in the module's `client_ids`.
- **An API that takes the pool's logins takes its test logins too**, with the same checks. Its definition does not change.

## What `rdk apply` refuses

| Refused | Why | Code |
| --- | --- | --- |
| Tests that name a call for logins, with no test login that has its scope | The test could not pass | `connection-test-login-missing` |
| A connection to a test login that the pool does not have | The same | `connection-test-login-unknown` |
| Tests with a login and no API | Nothing would be tested | `connection-no-calls` |
| A function that connects to a user pool | It has a role and no login | `connection-target-refused` |
| A function that names a call for logins | The same | `connection-call-token` |
| `allow_test_logins` in a pool's definition | Production would have test logins by mistake | `pool-test-logins-policy` |
| A scope that only a test login may ask for | Where test logins are off, nobody could make the call | `api-scope-no-client` |

## The life of a secret

[An app has two secrets at most, and the last cannot be deleted](https://docs.aws.amazon.com/cognito-user-identity-pools/latest/APIReference/API_AddUserPoolClientSecret.html).
AWS gives the value of an added one once. [It shows only the first, until that is deleted](https://docs.aws.amazon.com/cognito-user-identity-pools/latest/APIReference/API_DescribeUserPoolClient.html).

| When | What happens | Who has a secret that works |
| --- | --- | --- |
| The first deployment | Cognito makes a first secret with the app | Whoever can read Terraform's state |
| Straight after `terraform apply`, even one that failed | The pipeline adds another, whose value it throws away, and deletes the first | Nobody |
| Between runs | One secret is there | Nobody |
| A run of the tests | It adds one, gets a token, and deletes it at once | That run, in its memory |
| A run that dies halfway | Its secret stays until a later run deletes it, after 4 minutes at the earliest | Nobody |

- **One gap is left: the seconds until the first secret is replaced.** If that fails, the deployment fails and says so.
- **It can be repeated.** `replace-secrets.sh` leaves a login alone that has lost its first secret, and goes on where an earlier run stopped. After an
  apply by hand, the person runs it, as the generated README says.
- **If the plan fails, nothing is replaced**, as nothing was made. A first secret that an earlier run left is replaced by the next deployment that gets as
  far as the apply.
- **Two runs at once take turns**, for up to 5 minutes.
- **A token works for up to 15 minutes, and cannot be cancelled.** One is used for each login and run, and a longer run gets another. No secret or token is
  printed, and an error has none of what Cognito answered.

## What the tests are

`rdk apply` writes these for each call that needs a login, once:

- **All calls:** a request without a token is refused. This needs no login, so it runs in every environment.
- **`GET` and `HEAD`:** a request with a token gets an answer. `smoke.Core(t).LoggedInAs(smoke.PeopleTester(t))` is the API with the login.
- **Every other method:** the same, skipped until the user says what to send.

A request that AWS refuses for its token is tried again, as one that is signed is, for the same two minutes in all.

**Where test logins are off**, the tests that log in are skipped and the others run.

**The function gets the same `Login` as for a person.** `Subject` and `Client` are the app's ID, which stays the same. `LoggedInAt` is probably the zero time,
which counts as too long ago. So code that asks for a recent login refuses a test, which is right.

**On a laptop** the command is the same, with the person's own AWS login.

Cognito's own login pages are not tested.

## Permissions

| Role | May | On |
| --- | --- | --- |
| The tests' role | Add, list and delete the secrets of apps | The pools with this project's and environment's tags |
| The boundary | The same | The same |
| The apply role | The same, to replace the first secret | The same |
| The plan role | Nothing more |  |

- **AWS cannot limit this to one app**, only to a pool. It gives no way into a person's login: the apps that people use have no secret, and an app that was made without
  one can get none.
- **The list has IDs and dates, and never a value.** So the denial of it for both deploy roles is gone, as a denial would win over the apply role's permission. The
  plan role is still not allowed it.
- The boundary's own part goes from 2,803 to 3,179 of 6,144 characters.
- `RolesVersion` is 15, so each environment needs a new bootstrap.

## What it costs

[Cognito charges for each token](https://aws.amazon.com/cognito/pricing/) that an app gets for itself: US$0.00225 at the price of N. Virginia. That is one for each test login and run, with no
price by the month. Refused requests are free. AWS lets a pool give [150 tokens a second](https://docs.aws.amazon.com/cognito/latest/developerguide/quotas.html), and that cannot be lowered. So a stolen secret could cost about
US$1,200 an hour, which is one more reason to keep none.

## The live test

**Not done yet.** It has to show:

1. How soon a new secret works, and how soon a deleted one stops.
2. That the next plan is empty once the first secret is gone.
3. Whether CloudTrail hides the secrets.
4. An answer from the calls, and a refusal without the right scope.
5. That `dev`'s token is refused in `prod`, and that no app is made there.
6. That the plan role cannot get a secret that works.
7. That a copy of the apply role can make, change and delete all of it.
8. Whether the token says when the login was.

## Not chosen

- **A person made up for tests.** The role that logs them in could take over anyone's login, and a scope of our own needs a function that runs at each login.
- **A secret in Secrets Manager.** One that works would always exist.
- **A new app for each run.** Its ID changes, so the API's check would have to change each time.

## Left for later

The tests of an app in a repository without the pool, which cannot reach the test login yet.

## Sources

- AWS's API reference: [AddUserPoolClientSecret](https://docs.aws.amazon.com/cognito-user-identity-pools/latest/APIReference/API_AddUserPoolClientSecret.html),
  [DeleteUserPoolClientSecret](https://docs.aws.amazon.com/cognito-user-identity-pools/latest/APIReference/API_DeleteUserPoolClientSecret.html) and
  [DescribeUserPoolClient](https://docs.aws.amazon.com/cognito-user-identity-pools/latest/APIReference/API_DescribeUserPoolClient.html)
- [What IAM can limit in Cognito](https://docs.aws.amazon.com/service-authorization/latest/reference/list_cognito-idp.html)
- [What an HTTP API checks in a token](https://docs.aws.amazon.com/apigateway/latest/developerguide/http-api-jwt-authorizer.html)
