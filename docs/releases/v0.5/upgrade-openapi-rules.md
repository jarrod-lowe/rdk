- **The code check `openapi` asks for much more, so a document that passed before can fail, and stop a pull request, until you complete it.** Projects without an `http-api` notice nothing. Changing only texts deploys nothing new, but a new limit or pattern is kept: rdk's code refuses a request that does not fit it.

  All of [vacuum](https://github.com/daveshanley/vacuum)'s rules for OpenAPI 3 that can work with rdk are now errors. So are some of its rules from OWASP, and some of rdk's own. Most documents need this:

  - A description, a `contact`, a `license`, `servers` and `tags`. A description of each component, parameter and request's body, no two of them the same. One tag for each call, and a summary. `contact` has a name, a URL and an email address: to leave out the address, put `x-lint-ignore: contact-properties` beside the others.
  - An example of each schema and of each body, which fits.
  - A reply 403 for each call, as AWS gives it to a caller who may not make the call. A reply 401 too for a call with a login token. A reply 429 with a schema. `4XX` or `default` alone is no longer enough.
  - What is in each reply 200, 201 or 202. A type for each field, and `items` for each array. A `pattern`, a `format`, an `enum` or a `const` for each text, also in replies.
  - In a request, a `maxLength` for each text, also one with a `format`, a `maxItems` for each array, and a `minimum` and a `maximum`, or an `enum`, for each integer. For each object, `additionalProperties: false`, or a schema for the fields that it does not name. **With `false`, a request with a field that is not in the document gets a 400,** so look first at what your clients send. An object that an `allOf` makes of two or more cannot be closed: write it as one, with all the fields.
  - No component that nothing uses, and no `allOf` of only one schema. In OpenAPI 3.1 a `$ref` can have a `description` beside it.
  - Paths in `kebab-case`, and fields in `camelCase`. For a path such as `/v1/threads:modify`, put `x-lint-ignore: paths-kebab-case` in it.

  To see what is missing, run `rdk apply` and then `rdk-managed/pipeline/code-checks.sh openapi`. If a reply gains its content, the type of that reply in Go changes too, so your method may need an edit. To accept a finding, put `x-lint-ignore: <rule>` in the part of the document that it names, and the reason in a comment above that. A `.vacuum.yaml` of your own replaces all of these rules, and so nothing changes for a project that has one.

  When all the checks run together, the line of this check now counts the warnings of a document that passes.
