# Calls and files from web pages

**Status:** approved on 30 December 2026 (DD-57). Both parts are built, each in a pull request of its own. The live
test below has not run yet. It covers W12 and W14 of jmail-web's requirements.

An `http-api` and an `s3-bucket` each get one optional field, `cors_origins`: the web pages that may use them, by type of environment. rdk works out
the rest of CORS.

## The definition

```yaml
kind: http-api
name: core
openapi: api/openapi.yaml
cors_origins:
  dev: [https://app.test.example.com, http://localhost:5173]
  prod: [https://app.example.com]
```

`s3-bucket` takes the same field. Without it nothing changes, and no web page elsewhere can use the API or the bucket.

- **It is one list, or a list for each type of environment,** as `return_to` is in a `user-pool`. A type with no list and no `default` is an error. An
  empty list means no pages.
- **Each entry is exactly what a browser sends:** scheme, host and port. A path, a final slash, a `*`, capitals and a port that the browser leaves out
  (`:443`) are errors that say what to write.
- **`http` is only for the developer's own computer** (`localhost`, `127.0.0.1`, `[::1]`). Any address of that computer is refused for `prod`, with
  `https` too.
- **At most 20 entries** in a list, and none twice.

A single list, or `default`, also reaches `prod` if there is such an environment and `prod` has no list. Then `localhost` in it is an error too. Without an
environment of the type `prod` it is not. All of these errors have the code `cors-origin`.

## The bucket

A page can upload (`PUT`) and read (`GET`, `HEAD`) with a signed link from the project's own function. It can't list or delete.

| Setting | Value |
| --- | --- |
| Methods | `GET`, `HEAD`, `PUT` |
| Request headers | Any |
| Reply headers a page can read | `ETag`, `Content-Range`, `Accept-Ranges`, and S3's `x-amz-checksum-…` headers, each by its name |
| How long browsers remember | 2 hours, the most that Chrome allows |

- **Any request header is let through the check,** as the link itself fixes those that matter. S3 refuses a request that lacks a header that was signed, or has an `x-amz-` one that was not.
  A link can need `If-None-Match` and a checksum, for example.
- **The checksums are those that [GetObject](https://docs.aws.amazon.com/AmazonS3/latest/API/API_GetObject.html) can answer with** on 30 December 2026: `crc32`, `crc32c`,
  `crc64nvme`, `md5`, `sha1`, `sha256`, `sha512`, `xxhash3`, `xxhash64` and `xxhash128`. With them is `type`, which says whether one is of the whole file or of its
  parts' checksums. Without that a page can't check a file that was uploaded in parts.
- **The setting waits until the bucket's tags count for access,** as everything that is added to a bucket does (DD-21).
- **An empty list makes no CORS configuration,** as S3 takes none without a rule.
- Showing a picture or downloading by link works without any of this.

## The HTTP API

AWS answers the browser's check before a call (the preflight), so no function runs for it. rdk fills in the answer from the
OpenAPI document.

| Setting | Value |
| --- | --- |
| Methods | Those that the calls use |
| Request headers | `authorization`, `content-type`, and each header parameter in the document |
| Reply headers a page can read | Each reply header in the document |
| How long browsers remember | 2 hours |
| Cookies | Never |

- **A call with `{path+}` can name its headers in the document too.** rdk reads nothing else of its parameters and replies.
- **A header with a `*` in its name is an error,** as it would mean every header.

### Catch-all calls become one route for each method

A call for any method, such as `/v1/{path+}`, also catches the preflight. AWS then refuses it, as it has no login. This breaks the exact calls under
that path too, such as `GET /v1/startup`.

So in an API with `cors_origins`, rdk makes six routes for such a call: `DELETE`, `GET`, `HEAD`, `PATCH`, `POST` and `PUT`. AWS then answers the preflight
itself.

- **No open route is added,** and every call keeps its login check.
- **The document, the function's code and who may call stay the same.** Only `OPTIONS` no longer reaches the function.
- **A method that has a call of its own at the same path keeps it.** The call for any method gets the others.
- **Each route counts** towards the 299 that an API can have.
- **An empty list has the same routes,** so that all environments are alike.
- **An `options` call in the document is an error** together with `cors_origins`, as it would catch the preflight as well.
- **Adding `cors_origins` to a live API with such a call swaps its routes.** So does taking it out. Terraform
  makes and deletes them in no set order, so requests of that call may fail for a moment.

## Limits

- **CORS controls browsers only.** Logins and signed links still protect the data. A page elsewhere can send a simple request, but can't read the
  answer. Other programs ignore CORS.
- **A call that a role signs** needs headers such as `x-amz-date`, which are let through only if the document has them as parameters.
- **Each new URL costs one extra round trip,** because browsers remember the check for each whole URL.
- **An address must be known before the deploy.** A CDN without a domain name gets its address when it is made, so its first deploy comes before it can be
  listed.
- **A 404 for a path that no call has carries no CORS headers,** so a page sees it as a failed connection. Answers of 401, 403 and 429 do carry them.

## The live test

It ran on 30 December 2026, for buckets and APIs together, in a project with a `dev` and a `prod` environment in an account for tests. The real deploy roles
deployed it, and needed no new permission.

1. A page in Chromium on a listed address called the API, uploaded a file by a signed link and read it back.
2. Pages on other addresses could do none of these. `dev`'s address did not work on `prod`, nor `prod`'s on `dev`.
3. The listed page could read a 401 of the API, and S3's refusal to replace a file (412).
4. A catch-all call worked from a page. Its routes were swapped both ways while requests were running, five each second, and none failed. That was tried
   again with rdk's final order, in which nothing says that the new routes come first: four swaps, and none failed either.
5. Taking `cors_origins` out closed both. In API Gateway old and new answers to a preflight can alternate for a few seconds.
6. AWS keeps a stage's old description if it is told to have none, so each later plan had that change again. rdk gives a stage none now.

## What this rests on

Measured on 30 December 2026, in a small test API in Sydney, since deleted, and in Chromium 159:

| Tried | Result |
| --- | --- |
| Preflight of an exact call | 204, with the CORS headers |
| The same, beside a catch-all for any method | 401 or 403, for the exact call too |
| The same, with six routes in place of the catch-all | 204, with the CORS headers |
| An open `OPTIONS` route beside the catch-all | Works, but runs the function each time and is one more open route |
| Calls refused with 401, 403 or 429 | Have the CORS headers |
| Another site's page | A call with a login is never sent. A plain `GET` is sent, and the page can't read the answer |

S3's side was measured in the live test.

## Sources

- [CORS for HTTP APIs](https://docs.aws.amazon.com/apigateway/latest/developerguide/http-api-cors.html)
- [S3's CORS settings](https://docs.aws.amazon.com/AmazonS3/latest/userguide/ManageCorsUsing.html) and
  [S3's CORS errors](https://docs.aws.amazon.com/AmazonS3/latest/userguide/cors-troubleshooting.html)
