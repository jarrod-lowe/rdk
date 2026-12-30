- **The code check `openapi` asks for more, so a document that passed before can fail, and stop a pull request, until you complete it.** Projects without an `http-api` notice nothing. Changing only texts deploys nothing new, but a new limit is kept: rdk's code refuses a request that is over it.

  These are now errors: a call or a request's body with no description, a parameter with no description, and a call with no reply for a refused request (such as 400, `4XX` or `default`). So are a reply 200, 201 or 202 that does not say what is in it, a field with no type, an array with no `items`, and a tag that is not defined. In a request, each text needs a `maxLength`, also one with a `format`, each array a `maxItems`, and each integer a `minimum` and a `maximum`, or an `enum`.

  To see what is missing, run `rdk apply` and then `rdk-managed/pipeline/code-checks.sh openapi`. If a reply gains its content, the type of that reply in Go changes too, so your method may need an edit. To accept a finding, put `x-lint-ignore: <rule>` in the part of the document that it names, and the reason in a comment above that. A `.vacuum.yaml` of your own replaces all of these rules, and so nothing changes for a project that has one.

  When all the checks run together, the line of this check now counts the warnings of a document that passes.
