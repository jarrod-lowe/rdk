# Limited credentials for functions

**Status:** approved on 29 December 2026 (DD-37), and built. Live tests of both parts passed on that day. **Changed by DD-51** (30 December
2026): a value can come from the path of a call that a role signs, and a limit can have no values. See [that section](#values-from-the-path).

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
the only setting of a bucket that takes a value, and `rows` is the only one of a table. Its other rules hold too, with an `x` in place of each value.

With `read-write` the caller can list the folder as well, and only with a `Prefix` that starts with it. With `add-only`, each
upload must say that the file is new, as for a connection.

**Where a value comes from:**

| Source | What it is | For |
| --- | --- | --- |
| `token.<claim>` | A claim of the login token that API Gateway checked | HTTP APIs |
| `caller.role` | The name of the AWS role that signed the request, in the API's own account | HTTP APIs |
| `input.<field>` | A text field at the top level of the input | The project's own types |
| `rows` | Ids in the caller's own rows of a table | HTTP APIs, and the project's own types |
| `path.<variable>` | What the call is about, and not who makes it (DD-51) | Calls of an `http-api` that roles sign |

- A query, a header and a body are never sources: the caller types them. So is a path, but for [one case](#values-from-the-path).
- The name of a role's session is not one either, as whoever assumes the role chooses it.
- **A function has one kind of caller.** `token` and `caller` in one definition are an error. Two functions can share code.

`rows` is for ids that need a lookup, such as the accounts that a person belongs to. It has a section of its own below.

## What `rdk apply` refuses

- A limit on something the function has no connection to, or that allows more than the connection does.
- A value that nothing uses. (Until DD-51 also a limit without values.)
- An `ai-model` in `allow`. Every limit lets the function use the models that it connects to, as they are the same for every
  caller. Its policy gets one statement, `bedrock:InvokeModel` and `bedrock:InvokeModelWithResponseStream` on `*`, which the
  role narrows to those models.
- In a function that connects to an `ai-model`, another connection that gives leave to call models. Every limit would let it
  through.
- A wildcard directly after a value: `A#${account}*` for account `1` is also account `12`.
- A policy that could be over 2,048 characters, which is AWS's limit.

- A value with `from: rows` whose `in` is no table that the function connects to, or whose rows its connections do not let it read.
- In a function with such a value, a limit that could write the rows with the ids, whichever limit it is. Each `${...}` counts as
  any text.

## Ids from the caller's own rows

```yaml
connections:
  core-table:
    - { profile: read-write, rows: ["A#*"] }
    - { profile: read-only, rows: ["LOGIN#*"] }
limits:
  one-account:
    description: One of the caller's accounts
    values:
      account:
        from: rows
        in: core-table
        partition: "LOGIN#${token.iss}#${token.sub}"
        sort: "ACCT#${account}"
    allow:
      core-table:
        - { profile: read-write, rows: ["A#${account}#*"] }
```

- **`partition` is the partition key of the caller's rows.** It has one or more of the other sources in it. What is beside each
  follows the rules of a policy, and so do the values, so no two callers have the same key.
- **`sort` is how the sort key starts, and then the value.** The start ends with a character such as `#`, and not with a letter or a
  digit. Else `ACCT` would also find the rows of `ACCTS`.
- **A limit has one value from rows at most**, and others beside it as it likes. Values with the same `in`, `partition` and `sort`
  are read once for a call, whatever they are called.

In the function, for each call:

1. rdk checks the caller's values. If one is missing or unsafe, the caller is refused, and `Handle` does not run.
2. It queries the table by those keys, with the function's own credentials, and reads every page. The read is consistent, so an id
   that was taken away before the call does not count. **It leaves out rows that have expired**, as DynamoDB can keep them for days.
3. It skips a row whose id could not be a value, such as `ACCT#1#NOTE`: that is another kind of row. No id has a character that is
   beside its place in any limit that uses it.
4. More than 1,000 ids are an error, and never a shorter list. So is a failure of AWS. The error names neither a key nor an id.
5. `Handle` runs. `caller.Accounts()` lists the ids, sorted. `caller.OneAccount(ctx, id)` gives credentials for one, or
   `limits.ErrRefused` if it is not in the list.

**The rows are read again on each call.** Credentials for an id can be used again, as an id is looked for in the rows of this call
first.

**The client of DynamoDB is only in projects that need it.** The code is one file, `rows.go`, in the package that hides the role's
credentials.

**The roles are as before.** The function's own connection allows the query. `RolesVersion` stays.

## Values from the path

**Added by DD-51.** Some callers may use everything, and each call is about one thing: a message type adds mail to any account, and the
path says which. The reason against a path is that a person can type any. It does not hold for a role that is trusted with all of them.

```yaml
limits:
  one-account:
    description: The rows of the account that the path names
    values:
      account: { from: path.acct }
    allow:
      main: [{ profile: read-write, rows: ["A#${account}#*"] }]
  addresses:
    description: Which account has an address
    allow:
      main: [{ profile: read-only, rows: ["ADDR#*"] }]
```

**It guards against mistakes in the function's code, and not against a caller who names another account.** Any role that may make the call
gets the account that it names. To hold a caller to its own, use `caller.role`, a token or `rows`.

- **Only for a function that an `http-api` of the project calls, with calls that roles sign.** `rdk apply` refuses it for login tokens, for a queue, and
  for a function that only Terraform of the project's own calls, as rdk then knows neither the paths nor who signs. The function checks again: a
  request without a role, or with a token, is refused.
- **The variable is a whole segment.** `{acct+}` can hold several, so it does not count. At least one call of the function has to have the
  variable, or `rdk apply` stops and lists those there are.
- **The function goes by the route,** and not only by the event's `pathParameters`, where `{acct}` and `{acct+}` look the same. The value is the one
  that the method gets, as both read it from the event, where AWS has decoded it.
- **It has the same checks as any other value.** An unsafe one is a 403 before the user's code runs.
- **A call without the variable works.** Only `Config` of that limit fails, and it is not `ErrRefused`, as the fault is the code's: the caller gets
  a 500, and the log names the limit and the route. A value of the limit that refuses the caller still does so first.
- **Not in the `partition` of a value from `rows`**, which has to say who the caller is. A limit can have both a value from `rows` and one from the path.

**A limit without `values`** is the same for every caller. It is for what a call needs before anything is known of what it is about. `rdk apply` still
refuses more than the connections give, and a write to the rows with the ids. It does not refuse one that is as wide as the connections.
An empty `values: {}` is an error, so that there is one way to write it.

**Nothing new is deployed for it.** The role of any function with `limits` has what it needs, so `RolesVersion` stays.

**Live test, 30 December 2026,** through a real HTTP API, with calls that a role signed. A call for account `a` wrote and read `a`'s rows and files, and
AWS refused `b`'s, also with the two calls mixed and at once, and `1` did not reach `12`. `addresses:resolve`, with no account, read the addresses by a limit
with no values, and nothing else. An escaped `#`, `$` and `*` got a 403, so AWS does decode the path before the function gets it. An escaped `/`
matched no call at all.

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
only narrow. The statement is `NoResourceToName` (`LimitCallers` until DD-65), and rdk's own part of the boundary is 1,176 characters with it, at the longest
names (1,085 before). The plan and apply roles are as they were. (DD-41 has since made them 6 and 1,808, and DD-40 7 and 2,270.)

A limit's policy never has `sts:AssumeRole`. A role that is assumed does not keep the limit, so that is the one way round it.

## What this does not stop

- **Code that means to get round it.** The role's credentials are in the same process. This is for mistakes.
- **A person's other accounts.** With `from: rows`, a mistake can open the wrong one of the caller's own.
- **Another function that writes the rows with the ids.** It has to check what it adds.
- **Whoever may invoke the function directly.** They can send an event with any token in it.
- **Reading the ids in CloudTrail,** which records each call to STS with its policy.

## Cost at start-up

Medians of 60 runs of x86 builds on one development machine, and not in Lambda:

| | Without limits | With limits |
| --- | --- | --- |
| Start until the function asks for work | 3.4 ms | 5.5 ms |
| Zip | 5.15 MB | 6.96 MB |

With `from: rows`, in AWS on 29 December 2026: on a warm function with 512 MB, a call takes about 12 ms in all, and a new
caller's about 27 ms. The first call after a cold start takes 2.6 to 2.9 s with 128 MB and about 0.35 s with 1,024 MB, beside about
0.5 s to start. The first part's test had the same with 128 MB and no limits at all: it is the little CPU that comes with it.

## Left for later

- Functions that a queue starts. One batch can hold messages of several people.
