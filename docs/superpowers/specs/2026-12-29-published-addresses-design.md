# Published addresses

**Status:** approved on 29 December 2026 (DD-43). The two kinds and the deploy roles' permissions are built, with an `http-api`, a `queue`, a
`user-pool` or a module of the user's as the target. Nothing has run in AWS yet: see [the order of the work](#the-order-of-the-work).

A project publishes the addresses of its entry points, and another project in the same AWS account reads them. Nobody copies a URL, or an ARN
with an account number in it.

- The reader gets a new or changed address at its own next deployment.
- It reads from the environment with the same name, and cannot choose another.
- Any rdk project in the account may read the addresses of its own environment. No one approves each reader.
- Only addresses can be published: what rdk's kinds choose, or the outputs of a custom module that the definition names.
- A missing address is a warning, and never a failure.
- For now, all this is in one AWS account.

## Publishing

```yaml
kind: published-addresses
name: entry-points
description: Where jmail's API and login are
addresses:
  api: { target: api }
  login: { target: users }
```

A target in custom Terraform also says which outputs, and what others call them:

```yaml
addresses:
  raw-email:
    target: raw-email
    values:
      url: endpoint_url
      arn: function_arn
```

| Target | What is published |
| --- | --- |
| `http-api` (R4) | `url`, and `arn`, which is how the ARN of each call starts |
| `user-pool` (R9) | `issuer`, `login-url`, and `<client>-client-id` for each client in its definition. Not the pool's ID, its ARN or its scopes. Since DD-63 also `<login>-test-login`, for each test login with `used_by_projects`: how to log in, in JSON, with the pool's ID in it, or `off` |
| `queue` (R14, DD-44) | `url`, and `arn`, which a rule of EventBridge needs. Whoever sends also has to be in its `senders` |
| An event bus (R18) | To be set with it |
| `terraform` | The outputs that `values` names |
| A bucket, table, function or AI model | Refused: these are not entry points for other repositories |

- The definition's own name is not part of the address, so an address can move to another file, and nothing changes in AWS. For that, all
  that a project publishes is in one module call, `rdk_published_addresses`, by address and value. With a call for each definition, a move
  would be a delete and a create of the same parameter, in no order.
- Two definitions cannot publish the same address.
- The names of addresses and values have lowercase letters, digits and single dashes. In an environment variable they are upper case, with
  underscores. Two that would give the same variable are refused.
- `values` is refused where the kind of the target decides them.

**A kind says for itself what its definitions can publish** (`kind.AddressSource`). It is asked about one definition, with its fields, as two of a
kind can have different values. It gives each value's name, and the output that has it, or the entry of an output that is a map. If it makes
names from what the author wrote, such as the names of apps, rdk refuses one that is not in the right form, and two that come out the same. So a
new kind needs no change here.

## Reading

```yaml
kind: external-addresses
name: core
description: jmail core's API and login
project: jmail-core
addresses:
  api: [url, arn]
  login: [issuer]
```

There is one definition for each project that is read from, with all the addresses wanted from it. A function with
`core: [{}]` under `connections` gets `CORE_API_URL`, `CORE_API_ARN` and `CORE_LOGIN_ISSUER`.

- Empty means "not published yet", and the code must handle that.
- A custom module can connect too, and gets the same values.
- The connection gives addresses only. Leave to call an API comes with R16.
- The warning has the exact name that was looked for, as a misspelt name looks the same as a missing one.
- A project cannot read itself: a normal connection does that.

They are two kinds, as they share no fields but the name and the description.

## Where the addresses are kept

In SSM Parameter Store, in standard parameters, which are free, as plain text. The naming policy decides the names. The default is:

```text
/published/<environment>/<project>/<address>/<value>
```

jmail's documents have another form, `/jmail-core/<env>/api-url`. This one differs because whoever may look in a path sees everything below
it. A path for each environment that holds only addresses can be opened to every project there.

The policy also gives the two paths that permissions are built on:

| Path | Default | For |
| --- | --- | --- |
| The environment's | `/published/<environment>/` | Its projects may read |
| The project's inside it | `/published/<environment>/<project>/` | That project may write |

rdk checks what the policy answers, as for the path of the project's own parameters:

- Every name is inside its project's path, and that is inside the environment's.
- No environment's path holds another's, or overlaps the project's own parameters. So no project can be called `published`.
- Another project gets another path. rdk asks about one that does not exist.
- The policy is not told the account or the region.

**Both repositories need the same policy**, as the reader asks its own for the other project's names. If the two differ, the address looks
as if it is missing, and the warning shows the name.

**A repository without rdk**, such as `ses-mail`, writes to the names that the policy gives. That is a few lines of Terraform.

## What happens when

| Case | Result |
| --- | --- |
| Nothing is published | The deployment succeeds. The plan and the deployment warn, with each name |
| Some are missing | The same, for those |
| They are published later | The reader's next deployment fills them in |
| One is removed after use | A warning, and the value is empty from the next deployment |
| One is not plain text, or is over 512 characters | The deployment fails, and says which |

The reader looks up the other project's whole path (`aws_ssm_parameters_by_path`), without decryption. A lookup of one name would fail
when it is not there. The warning is a `check` block's, which reaches the job's log in the plan and in the deployment.

## The deploy roles

`RolesVersion` is 10, so an administrator has to bootstrap again.

- Both roles may read `/published/<own environment>/`. Every other parameter stays refused, but for paths that a definition opens (DD-34).
- The apply role may write only in `/published/<own environment>/<own project>/`, and only what has the project's tags.
- Both roles may list the details of parameters (`ssm:DescribeParameters`), which AWS cannot narrow. So any branch sees the names and
  descriptions of all parameters in the account, and not their values.
- Functions get no access to Parameter Store.

Building it settled these:

- **A look in a path is judged by the path**, without its last slash. So `/published/<environment>/<project>` may be read, and
  `/published` and another environment's path not. Neither may the history of a parameter, or many at once.
- **The apply role's permission asks for the project's tags on the parameter.** AWS counts the tags in the request for a new one,
  which was measured for the [raw Terraform](2026-12-25-raw-terraform-design.md).
- **The tags of a parameter** can be read only in the project's own part, for Terraform to compare them.
- **The statements that both roles have are in an inline policy of each**, `published-addresses`, and not in the shared one, whose room
  is for what definitions add. A test holds the two to be the same. When a definition opens a path of its own parameters, the denial of reading one parameter
  moves to the shared policy, as before, and leaves out the published path too.
- **The two paths may have 64 characters.** The default's longest is 41.

At the longest names, in characters:

| | Before | With this | Limit |
| --- | --- | --- | --- |
| The shared policy | 4,741 | 4,721 | 6,144 |
| Apply role, inline | 7,920 | 8,806 | 10,240, and a test stops at 8,900 |
| Plan role, inline | 470 | 1,143 | 10,240 |
| `roles.yaml`, in bytes, without its comments | 26,769 (43,288 with them) | 29,414 | 51,200, and a test stops at 30,000 |

**For R16:** a reader then has the exact ARN of an API at deployment, and a role of `test` cannot read one of `prod`. R16 must still check
the ARN, as a repository without rdk writes its own.

## What stays a risk

- An administrator, or a project with approved permissions, could write a false address.
- The output of a custom module could hold something that is not an address. The review is the only check.
- Readers use an old address until they are deployed again.

## Testing

- **In the suite:** the policy's answers, good and bad; each definition that is refused; and the generated Terraform of two projects, with the pipeline's
  own scripts and a stand-in for Parameter Store. It has nothing there, some there, all there, one of a wrong type and one too long.
- **In AWS,** which needs its own approval: two projects, each with `test` and `prod`.

## The order of the work

1. The two kinds, with custom Terraform as the target. *Built.*
2. `http-api` and `user-pool` as targets, after R4 and R9. *Built.*
3. The deploy roles, after R9's change to them. *Built.*
4. The live test.
5. jmail's documents, in a pull request of their own.
