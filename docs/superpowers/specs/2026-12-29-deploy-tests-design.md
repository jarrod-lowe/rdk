# Tests of what was deployed

**Status:** approved and built on 29 December 2026 (DD-45). It was tried in AWS, and not in GitHub: see [What was tested](#what-was-tested). It builds on
connections (`2026-12-21-connections-offers-design.md`) and on HTTP APIs (`2026-12-29-http-api-design.md`).

After the pipeline has deployed an environment, it runs the project's own Go tests against it. If they fail in development or stage,
production is not deployed.

## The definition

```yaml
kind: deploy-tests
name: smoke
description: Checks that the API answers after each deployment
connections:
  core: [{ calls: [getStartup] }]
```

- `connections` can name only an `http-api` (or an `external-api`, since DD-48), and has to name one. (Since DD-49 also a test login of a `user-pool`.) Anything else stops `rdk apply` (`connection-target-refused`,
  `connection-missing`).
- The name is also a Go package, a directory and part of a role's name, so it is held to the same letters as a function's
  (`bad-deploy-tests-name`).
- A project can have several. Each has its own role, and they run one after another in the same job.

## The files

| | Whose | What |
| --- | --- | --- |
| `rdk-managed/deploytest/` | rdk's | What is the same for all: the environment, signing, trying again, the checks of an answer |
| `rdk-managed/deploy-tests/smoke/` | rdk's | One method for each named call |
| `deploy-tests/smoke/core_get_startup_call_test.go` | The user's | The tests of one call |

rdk writes the last once for each call, and never changes it.

| What the user does | What happens |
| --- | --- |
| Names another call, or another API | It gets a file of its own, unless a test of the same name is in another file |
| Stops naming a call | Its file stays and does not compile. `rdk apply` says to delete it (`deploy-tests-outdated`) |
| Deletes a file and still names the call | It is written again. To have no tests, leave only the `package` line |
| Removes the definition | The directory stays, and `rdk apply` says so (`orphaned-deploy-tests`) |

### What the first tests check

- **Every call:** AWS refuses a request that is not signed.
- **`GET` and `HEAD`:** a signed request gets an answer from the function, and not a failure. A 404 of the user's own code and a 501 pass.
  Values for the path and for required parameters are the document's examples or defaults, or made up.
- **Every other method, and a call that takes any:** the same test is written, and skipped until the user says what to send.

A test can ask for the environment's name and type (`deploytest.Environment(t)`, `deploytest.EnvironmentType(t)`). Outside a deployment every
test is skipped, so `go test ./...` passes on a laptop and in the code checks.

### Refusals

AWS takes a while to use a new policy everywhere. So a signed request that AWS itself refuses is sent again for up to two minutes, which all
tests of a run share. rdk knows AWS's own refusal by its body, `{"message":"Forbidden"}` and nothing else. A 403 of the user's code
counts at once. `WithoutRetry()` takes the first answer, for a test that expects a refusal.

Since an API can have a name of its own (DD-69), any client also sends a request again if it never got to the API: DNS has no such name yet, or the server's certificate is for
another. It takes from the same two minutes. No other error is tried again, as the API could have got the request.

## The pipeline

```text
apply (dev, stage) -> deploy-tests -> apply-production -> deploy-tests-production
```

- **Without a definition both new jobs are skipped,** and production waits for the first deployments alone, as before. With no development or stage
  environment, the first tests are skipped, and production does not wait for them.
- **The apply job saves one output of Terraform's** (`rdk_deploy_tests`): for each definition its role and its addresses. The tests' job gets that
  as an artifact. It has no access to the state.
- **`deploy-tests.sh <environment>`** checks that every definition has a role of this account and its addresses, gets credentials for each, and runs
  `go test`. It fails if a test fails, if there is no test, or if all were skipped, but for production, where that is allowed. One
  definition's failure does not stop the others.
- **"Re-run failed jobs"** on GitHub runs only the tests again, and then production.
- A job has 15 minutes for one environment, and `id-token: write` and `contents: read`.

On a laptop, the same script reads the addresses in Terraform's state in S3, and uses the person's own login. It reads the state's object
itself, and not with `terraform output`, which would first have to download the AWS provider.

## The role

| Condition of the trust | Value | Why |
| --- | --- | --- |
| `aud` | `sts.amazonaws.com` | As for the deploy roles |
| `sub` | `repo:<owner>@<id>/<name>@<id>:environment:rdk-tests-<environment>` | This repository, and only the tests' job |
| `ref` | `refs/heads/main` | The subject has the environment and not the branch |
| `repository_id` | The repository's id | Holds even if the form of the subject changes |

It has the environment's IAM path, its boundary and its tags, and the policy of its connections. The repository's names and ids are the deployment's
own data, so they come with the account and the region, from the deployment's JSON.

`roles.yaml` does not change. The apply role may make a role with this path and boundary, whatever it trusts, and the boundary has had
`execute-api:Invoke` since HTTP APIs came.

## What was tested

- The module, with Terraform's own tests and a mocked provider: the trust, the boundary, the path and the policy.
- The generated code, compiled, and run by the script against a server that answers as API Gateway does.
- The jobs, for every way that those before them can end, and the script with stand-ins for `aws`, `curl` and `go`.

### In AWS

On 29 December 2026 (30 December in New Zealand), in an account for tests, with a project of its own, `dev` and `prod`. Terraform ran from a computer as the real
apply roles.

| What was asked | What AWS showed |
| --- | --- |
| Do the deploy roles make, change and delete the tests' role? | Yes, with `roles.yaml` as it was. The plan role's next plan was empty |
| Do the first tests pass as rdk writes them? | Yes, in both environments. The one that can write was skipped, in `prod` because of its type |
| Is the role held to its calls? | The three that were named got an answer. Another call of the API, `prod`'s API, buckets, the state and calling a function directly were refused |
| Who can use the role? | An administrator and the apply role were refused |
| Does a failing test fail the run? | Yes, and the message names the test |
| What if the definition names another call? | It got a file of its own, and its tests passed. A file that had been edited was left alone |

For the checks of its calls, the role's trust was opened to an administrator for a few minutes, as only GitHub can give a job's token.

**Not tested:** that GitHub's token gets the role with the conditions on `ref` and `repository_id`, which AWS documents, and a whole run of the
pipeline. Sending a request again, when AWS does not know a permission yet, was tried only against a stand-in.

## Left for later

Another repository's API, types for the answers, and other targets than an API: see the backlog. [The login for
tests](2026-12-30-test-login-design.md) has been built since.
