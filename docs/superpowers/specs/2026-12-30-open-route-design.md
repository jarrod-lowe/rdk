# An API route that is open on purpose (DD-56)

**Status:** approved on 30 December 2026, and built. [The live test](#what-the-live-test-has-to-show) in AWS has not run yet. It builds on the `http-api` kind (DD-39), its
published document (DD-48), tests of what was deployed (DD-45) and the rules for OpenAPI documents (DD-53).

An app needs some calls before anyone can log in. An `http-api` can open such a call to anyone, by name, with a limit on requests of its own. No
other call is open by mistake.

## The OpenAPI document

The document alone says that a call is open:

```yaml
paths:
  /v1/clients/{name}:
    get:
      operationId: getClient
      x-rdk-function: clients
      security: [{ anyone: [] }]
components:
  securitySchemes:
    anyone:
      type: http
      scheme: none
      x-rdk-auth: open
      x-rdk-requests-per-second: 5   # optional
      x-rdk-burst: 20                # optional
      description: An app needs this before anyone can log in
```

## What `rdk apply` refuses

| Refused | Why | Code |
| --- | --- | --- |
| `security: []`, an empty entry in it, or no `security` | As before: it is what a mistake looks like | `api-call-open` |
| An open scheme in the document's own `security` | It would open every call that says nothing | `api-call-open` |
| An open call with `{path+}`, or of any method | It would open calls that nobody named | `api-call-open` |
| An open scheme with no `description` | A reviewer has to see why | `api-call-open` |
| An open scheme that is not `type: http` and `scheme: none` | It would look like a check | `api-call-open` |
| Scopes on an open scheme, or another scheme beside it | Nothing would check them | `api-call-open` |
| The two limits on a scheme that is not open | They would do nothing | `api-document-extension` |
| A limit that is not a whole number from 1 to 10000, or to 5000 for the burst | The same as for the whole API | `api-document-extension` |
| Open calls and others in one function | A function has one kind of caller | `function-callers-mixed` |
| `limits` on a function that answers open calls | Nobody has been checked, so there is nothing to go by | `limits-not-accepted` |
| A function that connects to an open call | It needs only the address | `connection-call-open` |
| `where` for an open call, in tests | AWS checks nothing there, and not the path either | `connection-where-variable` |

## Limits on requests

Each open call has settings of its own on the stage. Each number comes from the first of these that has one:

1. the call's security scheme;
2. `open_requests_per_second` or `open_burst` in the `http-api`'s definition;
3. the same in a `policy/http-api`, which can differ by type of environment;
4. rdk: 5 a second, and 20 at one moment.

`GET /openapi.json` keeps its own, 1 and 10.

## The Terraform module

All calls are in one resource, `aws_apigatewayv2_route.this`, so to open or close one is a change in place. `open_routes` is a second input, with the open calls and
the limits that their schemes say. The plan stops if a route has the type `NONE` and is not in that list, if one in the list has any other check, if it takes any method or
any path, or if the list has a route that is not there.

**The order matters,** as AWS refuses settings on the stage for a route that is not there. The stage depends on the routes, so Terraform does the routes first. When a route goes, its
settings stay on the stage, and AWS refuses every change of the stage until they are deleted. Terraform's provider deletes them before it changes the stage.

The first design had `create_before_destroy` on the routes, as AWS was thought to refuse to delete a route that has settings. The live test showed that it does not, and that it
refuses a second route that differs from another only in a variable's name. So the setting is gone: with it, such a rename of an open call failed on every try.

| Change | Order | How it is known |
| --- | --- | --- |
| Add an open call | Route, then stage | The test with a stand-in for AWS |
| Open a closed call | Route in place, then stage | The same |
| Close an open call | Route in place, then stage | The same |
| Remove an open call, the last one too, and its function | Route, then its settings, then the integration | The same |
| Destroy everything | Stage, then routes | The same |
| Rename only a variable of a path | Either route first, or both at once. AWS may refuse the first try, and takes the second | The same |

All of them worked in AWS too.

**The function changes before the routes.** Its new code knows only the new name of a path, and only the calls that are still its own. So a call whose path's variable is renamed answers
404 until its new route is there, and so does `/openapi.json` when another function takes it over. In AWS that was some 10 seconds.

The test uses the real Terraform and the real provider. The stand-in does what AWS did in the live test.

## What the function gets

- **The request has no `Caller`.** It is checked against the document as any other. AWS says nothing of who sent it, and rdk adds nothing.
- **The code of a call says which check it has.** `httpapi.Open` is one more, beside a role's and a login token's. A call that says none is refused to everybody.
- **The file that rdk writes for the call's method** says that anyone may make it.

## The published document

The call has `security: []`, and the open scheme is left out. A project that reads the document sees an open call, as before, and cannot name it in a connection.

## Tests of what was deployed

`deploy-tests` can name an open call of an API in the same project. rdk writes one test for it: a request with no signature and no token gets an answer. There is none that it is
refused. A call that is not `GET` or `HEAD` is skipped until the user says what to send, as before.

No client signs a request for an open call, or sends a token. If AWS itself refuses one, it is sent again for up to two minutes, as the deployment that opened the call may be a moment old.

The role gets no permission for it. If all the calls that the tests name are open, the role has no policy.

## What a reviewer sees

The generated README lists each open call beside the others, as `open to anyone`, with its reason and its limit. So a pull request that opens a call changes that list.

## The check of the document

An open call needs no reply 403 or 401, as nobody is refused. It needs a 429, as each has a limit. The rule `rdk-forbidden-reply` is now a function in JavaScript, as it has to look at the
call and at its scheme. For every other call it asks for what it did.

## Permissions

None change. The deploy role may make open routes since DD-48, and `RolesVersion` stays. AWS cannot hold that to a path, so for Terraform of a project's own only the review
guards a route.

## What the live test has to show

1. **AWS does what the stand-in does:** it refuses settings for a route that is not there, and to delete a route that has some.
2. **Each change in the table above works,** in one deployment. A call that is opened, and one that is closed, keeps its route's ID.
3. **After a call is closed,** a request that nobody signed is refused, and how soon.
4. **An open call answers** a request without a signature, and AWS calls the function with nothing about a caller.
5. **A flood of one open call gets 429** by its own limit, while the other calls and the document still answer.
6. **For how long an opened call has the API's limit** and not its own.
7. **What happens when only a path's variable is renamed.** If AWS refuses the new route while the old one is there, each try fails, and the call has to go in one deployment and come
   back in the next.
8. **The tests of a deployment pass** with a role that has no policy, for a definition whose calls are all open.

### What it showed, on 30 December 2026

Two environments in one account, deployed and deleted by the real apply roles, from a computer and not by GitHub. It cost about US$0.57.

1. AWS refuses settings for a route that is not there. It does not refuse to delete a route that has some, and it refuses a second route that differs only in a variable's name. The
   module changed for that: see "The order matters". What follows was seen with the changed module.
2. Each change in the table worked in one deployment, but for the rename of a signed call, which AWS refused at first and took at the second try. The rename of the open call
   worked at the first. A call that was opened or closed kept its route's ID.
3. After a call was closed, AWS refused requests that nobody signed 3 seconds after the route had changed. The function refused them 12 seconds before that.
4. An open call answered a request without a signature. All other calls refused one.
5. A flood of 24 requests a second at one open call, for 10 seconds, got 159 answers of 429 and 78 of 200. The other call and the document answered every time.
6. A call that was opened had the API's limit, and not its own, for about 6 seconds.
7. While `/openapi.json` went from one function to another and back, 11 of 65 requests for it failed. While a call's variable was renamed, it answered 404: for some 10 seconds, or until
   the second try if AWS refused the first.
8. The tests of a deployment passed as a role without a policy.

**Not tested:** GitHub's pipeline with an open call, and a login by a person with the pool's details.

## Not chosen

- **`security: []` as the way to open a call.** It is OpenAPI's own word for it, and also what is left when somebody deletes a check.
- **A list of open calls in the definition,** or in both places.
- **An administrator's approval.** AWS cannot hold one to a path.
- **A resource of its own for open routes.** To open or close a call would delete a route and make another, with requests refused in between, or both there at once.
