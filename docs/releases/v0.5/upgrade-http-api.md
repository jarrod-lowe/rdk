- **rdk can make HTTP APIs, and an administrator has to run `bootstrap.sh` again in every account**, whether or not you use this. Until then every apply stops before it changes anything, and a plan warns. The new roles can make an API and what is in it, and functions can call one. Nothing else that is deployed changes.

  A new kind of file, `kind: http-api`, points to an OpenAPI document in your repository, and sends each call in it to a function. No call of yours can be open to everybody: AWS lets in only what is signed by a role that may make that call. There is always a limit on requests, and a log. Another new kind, `policy/http-api`, can change the numbers by type of environment.

  **No route of rdk's is open by accident.** `rdk apply` refuses a call without a check of the caller, and so does the Terraform module that makes the API. The one open route is `GET /openapi.json`, which another note describes. A Terraform module of your own can open a route, and only the review of the pull request guards that. The README shows how.

  You write one Go method for each call, with types that rdk makes from the document. rdk checks each request before your method gets it, and a wrong one gets a 400 that names the field and never shows the value. A function behind an API has no `input` or `output` of its own, and may have `limits`. If a call is renamed or removed, your files stay, and `rdk apply` says what to do with them. A project with an API needs two more Go modules, which `rdk apply` names.

  A function that connects to an API names the calls that it may make, and can make no other. The README has examples.

  A new code check, `openapi`, looks at the documents of projects that have an API. A module of your own that connects to an API gets its access as one finished policy.

  rdk's part of the permissions boundary is 147 characters longer. A repository whose modules ask for a lot in `access` may now have too much: `rdk apply` then says so, and by how much.
