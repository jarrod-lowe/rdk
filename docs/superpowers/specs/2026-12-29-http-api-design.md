# The HTTP API kind

**Status:** approved on 29 December 2026 (DD-39). Both of its parts are built, and ran in AWS in the live test
below. It builds on policies (`2026-12-27-policies-design.md`) and on connections
(`2026-12-21-connections-offers-design.md`).

A kind that reads an OpenAPI document and sends each call in it to a function. No call can be open to everybody, but for the one that
rdk adds since [DD-48](2026-12-30-external-apis-design.md), `GET /openapi.json`, and those that the document opens by name since
[DD-56](2026-12-30-open-route-design.md).

| Part | What it adds |
| --- | --- |
| 1 | The kind, reading and checking the document, the lint check, routes, limits, the log, the policy, the roles, and connections |
| 2 | Typed requests and replies, checks of the data, and a method for each call |

## The definition

| Field | Default | What it is |
| --- | --- | --- |
| `openapi` | | The document's path from the root of the repository: `.yaml`, `.yml` or `.json` |
| `requests_per_second` | 50 | What the API takes over time, 1 to 10,000 |
| `burst` | 100 | What it takes at one moment, 1 to 5,000 |
| `log_retention_days` | 30 | How long the log is kept, of the numbers that CloudWatch has |

The last three also come from a `policy/http-api`, under `defaults`. It has nothing to choose by name yet.

## The document

It is ordinary OpenAPI, 3.0 or 3.1, with two words of rdk's: `x-rdk-function`, for the whole document, a path or a call, and
`x-rdk-auth: iam`, on a security scheme. AWS's `{path+}` and `x-amazon-apigateway-any-method` are read too, and any other `x-rdk-*`
or `x-amazon-*` is refused. An unknown one could be a word that was meant to protect a call.

| Refused | Why |
| --- | --- |
| A call with no `security`, with `[]`, or with `{}` as a choice | Anyone could make it |
| A security scheme that rdk does not know | rdk would have to guess |
| A variable that is not a whole segment, such as `/labels/{id}:restore` | AWS refuses it too |
| A `*` as text in a path | It is a wildcard in an IAM policy |
| A `$ref` out of the document, or to nothing | One file says it all |
| A schema that cannot be checked | It would look like a rule that is kept |
| A list in the query with `explode: false` | AWS's signer escapes every comma, so its values could not be told apart |
| More than 300 calls | AWS's normal limit |
| A function with a timeout of more than 30 seconds in any environment | AWS stops waiting then |
| A function in two APIs | Its code is made from one document |
| `input` or `output` in the definition of a function that a call names | The document says it |

## What is made

- **An API, and its one stage, `$default`**, which deploys each change by itself. The stage waits for the calls, so a new API
  answers nothing before each call has its function.
- **One integration for each function**, and one route for each call, with `AWS_IAM`. (Since DD-46 also with a login token.)
- **One permission on each function**, for this API alone. It is for every call of the API, as Lambda's limit on the size of a function's
  policy is soon reached with one for each.
- **A log group**, with a name by the naming policy, and a policy that takes this API's log and no other's.

The stage has no tags, so rdk's Terraform has a second provider, `aws.untagged`. Only a kind that says so gets it. A module of the
user's does not.

The log is one line of JSON: `time`, `requestId`, `method`, `route`, `status`, `responseLatency`, `caller` and `sourceIp`. DD-46 added
`sub` and `client`.
`route` is the call as the document has it, such as `GET /threads/{id}`. A test holds the module to that list.

## The code of a function

| Files | Whose | What is in them |
| --- | --- | --- |
| `rdk-managed/httpapi/` | rdk's | The same for each API: it finds the call, checks the caller and the request, and makes the answer |
| `rdk-managed/api/<function>/` | rdk's | The function's types, the schemas, the interface `Calls`, and `New`, which makes a dispatcher of it |
| `rdk-managed/lambda/<function>/main.go` | rdk's | Calls the user's `New`, and gives the result to the dispatcher |
| `handlers/<function>/handler.go` | The user's | `Handler` and `New` |
| `handlers/<function>/<call>_call.go` | The user's | The call's method, which answers 501 until it is written |
| `handlers/<function>/problem.go` | The user's | The format of an answer that no method gave |

rdk makes each of the user's files once. Later:

| What changes | What happens |
| --- | --- |
| A call is added | It gets a file. Not if `Handler` has the method already, in a file with another name |
| A call is renamed | The new name gets a file. The old one stays, does not compile, and `rdk apply` says to move its code |
| A call is removed | Its file stays, does not compile, and `rdk apply` says to delete it. A method of a call for any path does compile, so there the warning is all |
| A function starts to answer an API | The calls get files beside `handler.go`. `rdk apply` says that `Handle` is never called now |
| A function stops answering one | `rdk apply` first asks for `input` and `output`, then says which files to delete, and that `Handle` is needed |
| `limits` are added or removed | Every method gets or loses an argument. The compiler names each one |

Each value of a list in a query has its own name, `tags=a&tags=b`, and a comma is part of a value, escaped or not. rdk refuses a list with
`explode: false`, which would be one value with commas, `tags=a,b`. AWS's signer for Go escapes every comma before it sends the
request, so `tags=a,b` arrives as `tags=a%2Cb`, and a value with a comma could not be told from two values.

A kind that calls functions implements `kind.FunctionCaller`. For each function it says what AWS sends and gets back, which package makes a
handler of the user's methods, how long it waits, and where a limit can take a value from. rdk does the rest for any such kind.

## Who may call

A connection has `calls`, a list of `operationId`s. The function gets `<NAME>_URL`, and a policy for
`execute-api:Invoke` on each call's ARN, with a `*` for each variable.

A `*` in an ARN matches any text, slashes included. So the policy also has denials:

1. One more segment where a variable takes one, as in `GET/threads/*/*`, unless that would block a call that was named.
2. Each other call that is still in reach.
3. `*%2F*` and `*%2f*`, if a named call has a variable of one segment.

A call with any method has seven ARNs, less those of a method that has a call of its own.

`accessTo` finds what is in reach by a search over every path that there can be, one segment at a time, and follows AWS's rule for
which route a request goes to. If a denial would block a request for a named call, there is no policy that says what was asked, and
`rdk apply` stops with both names (`connection-calls-overlap`). Two examples, for an API with a call `/{rest+}`:

- `GET /threads/{id}` alone works: anything with one more segment is denied.
- `GET /threads/{id}` together with `GET /threads/{id}/messages` does not. `GET /threads/a/b` goes to `/{rest+}`, and what would
  deny it also denies `GET /threads/a/messages`. Name the rest too, or give the two calls to two functions.

A module of the user's gets a policy with a denial as finished JSON, and not as statements, so that its author cannot leave the
denial out.

## Permissions

| Role | Gets | On |
| --- | --- | --- |
| Both | `apigateway:GET` | `/apis/*` with this project's and environment's tags, or with neither |
| Apply | `apigateway:POST` | `/apis`, with both tags |
| Apply | `apigateway:POST`, `PATCH`, `DELETE` | `/apis/*` with both tags, and not with rdk's tags in the request. A route only with `AWS_IAM`, or since DD-46 with `JWT`, or since DD-48 open |
| Apply | `apigateway:POST`, `PUT`, `DELETE` | `/tags/*`. AWS checks each change on the API as well |
| Apply | `logs:CreateLogDelivery`, `UpdateLogDelivery`, `DeleteLogDelivery`, `GetLogDelivery`, `ListLogDeliveries` | The account, and only when API Gateway asks |
| The boundary | `execute-api:Invoke` | `$default` stages of any API of the account and region |

### Open routes

**Superseded by [DD-48](2026-12-30-external-apis-design.md):** the deploy role may make open routes, as each API has one. What follows is how it
was, and still is for `CUSTOM`.

The deploy role is refused a route with any check but `AWS_IAM` (or `JWT`, since DD-46), by `ForAllValues:StringEquals` on `apigateway:Request/RouteAuthorizationType`.
The key is not there in a request about anything else, and `ForAllValues` lets that through.

| Tried in AWS | Result |
| --- | --- |
| A new route with `NONE`, or with nothing about who checks it | Refused |
| Opening a route that is there | Refused |
| A route with `AWS_IAM`, another change of a route, and all that the module makes | Allowed |
| An API that is made together with an open route ("quick create") | **Allowed.** Only Terraform of the user's own can ask for it |
| An open route of a user's module, before and after an administrator approves its `permissions` | Refused, then allowed. Any other route can be opened then too |

### For the log

Every change of a stage that has a log, even of its throttle alone, needs the five actions above, and they are for the whole account. AWS has no
ARN, tag or condition key of its own for them: our log group's ARN and our tags were each refused in the live test. But API Gateway
calls them with the role's credentials, so `aws:CalledVia` holds them to it, and there the role may change only stages of its own API.
The same condition with another service's name is refused.

### Whose lines the log takes

AWS puts a policy on a log group that takes an API's log, and it lets every API of the account write there. In the live test one project's
role sent its API's log, with lines of its choosing, to the group of another project's API. The other's own lines went on arriving, so it
can add, and stop nothing. Three forms of a policy were tried on the other's group:

| The group's policy | The other project's stage | This API's own log |
| --- | --- | --- |
| AWS's own | Its lines arrive | Arrives |
| AWS's, but only for streams named `<api-id>_*` | AWS refuses the change of the stage | Arrives. But when its stage is changed, AWS adds its own statement again, for every stream |
| AWS's own, and a denial for all streams but `<api-id>_*` and the one by which AWS checks a new log | AWS takes the change, and no line arrives | Arrives, also after its stage is changed or made again. AWS leaves the policy |

The module has the third. It needs the API's id, so the order is the API, the group, the policy, the stage. AWS does not document how it
names the streams: see DD-39.

### What else AWS lists

AWS's [list](https://docs.aws.amazon.com/apigateway/latest/developerguide/http-api-logging.html) for the log has more, which were not needed:

| Action | Why not |
| --- | --- |
| `logs:PutResourcePolicy`, `logs:DescribeResourcePolicies` | AWS lets its delivery service write by a policy on the log group, and the role may set that on its own groups. There is no policy for the account |
| `logs:CreateLogGroup` on everything | The group is there before the stage |
| `logs:GetLogEvents`, `logs:FilterLogEvents` | They read logs. Both roles are denied those (DD-34) |

## The live test

On 29 December 2026, in an account for tests, with a project of its own, `dev` and `prod`, and the roles from the project's own template.

| What was asked | What AWS showed |
| --- | --- |
| Do the pipeline's roles make, change and destroy an API? | Yes, and each plan after it is empty. A call moved to another function, and a function was taken out, each in one apply |
| What does a user of the API see while a call moves? | For a second or two, a 404 or a 500, as the route and the functions do not change at one moment |
| Which permissions does the log need? | Five, see [above](#for-the-log) |
| Does AWS judge a stage without tags by its API's? | Yes. The roles were refused each change of `prod`'s API, of another project's, of one without tags, and of `prod`'s stage |
| Is an unsigned call refused? | Yes, with a 403. A path that is no call is a 404 |
| Can the deploy role open a route? | Not with the condition [above](#open-routes), but for an API that is made together with a route |
| Is a function held to its calls? | Yes: refused another call that its path matches, a path below, another method, and the other environment's API |
| Can another way to write a path get round a denial? | No, of 30 tried. AWS decodes the path and joins double slashes before it picks the route, `%2F` included, and IAM refused each that reached a call that was denied |
| Does AWS take `/threads:modify`? | Yes. It refuses `/labels/{id}:restore`, as rdk does |
| What does the throttle count? | The whole API. At 5 a second, about 60 of 200 requests in 10 seconds got through, to one call or over four. The rest got a 429 |
| Is a wrong request refused as the document says? | Yes, with a 400 in the project's own format, and the method does not run. The value is in no log |
| Does an escaped comma stay in its value? | Yes, `tags=a%2Cb&tags=c` is two values, also when AWS's signer for Go sends it |
| How long does a function take to start? | Without the checks 0.41 seconds, with them 0.38, and 0.44 with sixty schemas in one body (medians of ten). A later request takes 9 to 18 ms |
| Do `limits` hold for a function behind an API? | Yes, on a bucket's folder and on a table's rows |

The log has what the table says, and no path or query. `caller` has the name of the session of who signs in.

## Left for later

Login tokens (built since, in [DD-46](2026-12-30-login-tokens-design.md)), a role of another repository that may make some calls (designed in
[DD-48](2026-12-30-external-apis-design.md)), a ready-made
client, REST APIs, domain names, CORS (built since, in [DD-57](2026-12-30-cors-origins-design.md)), WebSockets, and calls in a function's `limits`.
