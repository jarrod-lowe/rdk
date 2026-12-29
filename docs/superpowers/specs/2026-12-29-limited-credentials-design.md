# Limited credentials for functions

**Status:** approved on 29 December 2026 (DD-37), and built. It has not run in AWS.

A function's role has to reach what all its callers together need. A definition can now say what **one call** may reach,
by who made it. rdk gets credentials that can do only that, and the function's code never has its role's own.

## In short

- `limits:` in a `lambda` names what one call may do. `connections:` stays the most that the function may ever do.
- AWS does the narrowing: `sts:GetScopedCredentials` returns credentials that can do only what both the role and a policy
  allow. rdk writes that policy.
- The code gets no other credentials. There is no way to ask for the role's own.
- A function without `limits:` is generated as before.

## The definition

```yaml
kind: lambda
name: files
description: Serves each person their own files
connections:
  uploads:
    - profile: read-write
limits:
  own-files:
    description: The caller's own folder
    values:
      user: { from: token.sub }
    allow:
      uploads:
        - profile: read-write
          folder: "users/${user}"
```

`allow` has the same settings as a connection to that target, so a limit is written as the access it narrows is. `folder`
has no slash at the end, as in a connection (DD-36): `users/${user}` is for `users/<user>/…`, and rdk writes that slash. It is
the only setting that takes a value. Its other rules hold too, with an `x` in place of each value.

With `read-write` the caller can list the folder as well, and only with a `Prefix` that starts with it. With `add-only`, each
upload must say that the file is new, as for a connection.

**Where a value comes from:**

| Source | What it is | For |
| --- | --- | --- |
| `token.<claim>` | A claim of the login token that API Gateway checked | HTTP APIs |
| `caller.role` | The name of the AWS role that signed the request, in the API's own account | HTTP APIs |
| `input.<field>` | A text field at the top level of the input | The project's own types |
| `rows` | Ids in the caller's own rows of a table | Later, with the table kind |

- A path, a query, a header and a body are never sources: the caller types them.
- The name of a role's session is not one either, as whoever assumes the role chooses it.
- **A function has one kind of caller.** `token` and `caller` in one definition are an error. Two functions can share code.

`rows` is for ids that need a lookup, such as the accounts that a person belongs to. rdk reads the caller's rows on each
call, and gives credentials only for an id that is there.

## What `rdk apply` refuses

- A limit on something the function has no connection to, or that allows more than the connection does.
- A limit that narrows nothing, and a value that nothing uses.
- An `ai-model` in `allow`. Every limit lets the function use the models that it connects to, as they are the same for every
  caller. Its policy gets one statement, `bedrock:InvokeModel` and `bedrock:InvokeModelWithResponseStream` on `*`, which the
  role narrows to those models.
- In a function that connects to an `ai-model`, another connection that gives leave to call models. Every limit would let it
  through.
- A wildcard directly after a value: `A#${account}*` for account `1` is also account `12`.
- A policy that could be over 2,048 characters, which is AWS's limit.

## In the function

1. Lambda starts `bootstrap`, a small program with none of the user's code. It takes the credentials out of the
   environment, and starts the function, which is beside it in the zip. The credentials go through a pipe.
2. The generated `main` takes them from the pipe, and keeps them where nothing exported can reach.
3. For each call, rdk reads the values and checks them. If one is missing or unsafe, the user's code does not run. An HTTP
   caller gets a 403.
4. The handler asks for a limit by its name, and gets an `aws.Config` with only those credentials.

**Why a program of its own.** Go runs package variables and `init` functions before `main`. If the function took the
credentials out of its own environment, such code would already have had them. A client in a package variable is
ordinary Go, so that would be a mistake and not an attack.

**An ordinary AWS client has no credentials,** and says so. The launcher takes out every variable that an SDK reads
credentials from, and turns off the instance metadata service.

**Values** are refused if they are empty, `.` or `..`, longer than 256 characters as they are written in JSON (so a quote
counts as two), not printable ASCII, or if they hold `*`, `?`, `$` or a character that is directly beside their place in the policy. Errors name the value, and never quote it.

**Credentials are used again** for the same limit and values, until a minute before they expire. At most 100 sets are kept.

**Traces.** Each AWS call with limited credentials has a span, and so has the call to STS. Spans hold no value of the
caller's and no text of AWS's errors, which can quote a key. The collector is a process of its own, which Lambda starts with the
role's credentials, so limits need no permission for X-Ray.

## Permissions

The role of a function with `limits:` may call `sts:GetScopedCredentials`, and no other role may. The permissions boundary
allows it, so `RolesVersion` is 5, and every environment needs a bootstrap. The action has no resource to name, and can
only narrow. The statement is `LimitCallers`, and rdk's own part of the boundary is 1,176 characters with it, at the longest
names (1,085 before). The plan and apply roles are as they were. (DD-41 has since made them 6 and 1,808, and DD-40 7 and 2,270.)

A limit's policy never has `sts:AssumeRole`. A role that is assumed does not keep the limit, so that is the one way round it.

## What this does not stop

- **Code that means to get round it.** The role's credentials are in the same process. This is for mistakes.
- **A person's other accounts.** With `rows`, a mistake can open the wrong one of the caller's own.
- **Whoever may invoke the function directly.** They can send an event with any token in it.
- **Reading the ids in CloudTrail,** which records each call to STS with its policy.

## Cost at start-up

Medians of 60 runs of x86 builds on one development machine, and not in Lambda:

| | Without limits | With limits |
| --- | --- | --- |
| Start until the function asks for work | 3.4 ms | 5.5 ms |
| Zip | 5.15 MB | 6.96 MB |

A caller's first call also waits for STS, which is not measured yet.

## Left for later

- `rows`, and limits on the rows of a table: with the table kind.
- Functions that a queue starts. One batch can hold messages of several people.
