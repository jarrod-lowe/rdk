# Publishing a web app

**Status:** approved on 30 December 2026 (DD-59), built, and tested in AWS: see [What was tested](#what-was-tested). It builds on
`2026-12-30-typescript-design.md` (DD-52) and `2026-12-30-cdn-design.md` (DD-54), and covers W2 and W3 of jmail-web's requirements.

A `typescript` definition can name a bucket. The pipeline then puts the app there in each deployment, straight after Terraform.

## The definition

```yaml
kind: typescript
name: web
description: The web app
bucket: site-files
keep_old_files_days: 30
```

| Field | Default | What it is |
| --- | --- | --- |
| `bucket` | None | The `s3-bucket` that the app is published to. Without it the app is only checked and built |
| `keep_old_files_days` | 30 | From 1 to 365: how long a file stays after a newer version replaced it. It needs `bucket` |
| `settings_source` | None | The https address of the app's [settings](#settings), or one for each type of environment. It needs `bucket` |
| `settings_allowed_addresses` | None | The addresses that may be in the settings, or such a list for each type of environment. Required with `settings_source`, and refused without it |

`rdk apply` refuses:

| What | Why | Code |
| --- | --- | --- |
| A `bucket` that is not defined, or is no `s3-bucket` | There is nowhere to publish | `reference-resource-unknown`, `reference-kind` |
| Two apps with one bucket | Each would replace the other | `app-bucket-shared` |
| A connection to the bucket that can write, which a connection with no profile can too | It could change the app, and what it writes would be deleted | `app-bucket-written` |
| A retention with `remove_after_days`, for the bucket or a folder, in any type of environment in use | An app that nobody deploys for so long would be gone | `app-bucket-removes` |
| A type of environment in use with no `settings_source`, or no list of addresses | The deployment would have no settings | `environment-value-missing` |
| An address that is not plain | Programs could read it in different ways | `app-address` |
| A `settings_source`, and no `settings.sample.json` in the app that is there | Nothing would say what the app needs | `app-sample-missing` |

`public/assets/`, `public/.rdk/` and a `public/settings.*.json` are refused by `typescript.sh`, in `ts-lint`, `ts-test`, `build` and `dev`, on a laptop as in the pipeline. This is so for an app with no bucket
too, so that a bucket can be added at any time.

## What a deployment does

`rdk-managed/pipeline/publish.sh <environment>` runs in the apply job after `terraform apply`, and never if Terraform failed. The job gets the build as
the artifact `rdk-typescript`, only if there is an app with a bucket. It runs none of the app's code.

For each app:

1. **A bucket where rdk has never published has to be empty.** rdk's mark is an empty object, `.rdk/published`. If there are files and no mark, the script stops. Somebody
   may have put them there on purpose, so the message says to find out, and does not say to delete them. If there is nothing, the mark is written first.
2. **`assets/`,** where every file has a hash in its name: `Cache-Control: public, max-age=31536000, immutable`.
3. **The settings,** if the app has some: `settings.<hash>.json`, with the same `Cache-Control` as `assets/`.
4. **The other files,** which keep their names: `Cache-Control: no-cache`.
5. **`index.html`,** also `no-cache`, with its marks filled in. This makes the version live. If anything failed before, the old one still is.
6. **The files of older versions,** as below. If this fails, the version is live, and the job fails so that somebody sees it.

An app that fails does not keep the next one from being published, and the job fails.

### Old files

A file that is not of this version gets a mark, an empty object `.rdk/replaced/<YYYY-MM-DD>/<its name>`, with today's date in UTC.

- **A file that is current again loses its mark.**
- **A file whose mark is older than `keep_old_files_days` is deleted, and then its mark.** The day of the mark does not count, so a file stays for the whole number of days
  at least.
- **A file of the current version is never deleted,** whatever its mark says.
- **A mark is void if its file was uploaded after it.** Every version uploads all its files, so that file was current again, and a deployment that failed
  left the mark. It gets a new one.
- **Whatever else is in `.rdk/` stays.**

Only a deployment looks, so nothing is deleted while nobody deploys.

### What it asks of AWS

The deploy role may not read what is stored (`s3:GetObject*` is denied but for the state), and S3 counts an object's metadata and tags as that. So the script makes three
calls, and a test fails if it makes another: `ListObjectsV2`, `PutObject` and `DeleteObject`. The role has these for the project's own buckets, so no role changes.

- **One list, made before the uploads,** serves steps 1 and 6. The AWS CLI gets all its pages.
- **What is refused (`AccessDenied`) is tried again for two minutes.** S3 takes a while to count the tags of a new bucket, and the role is allowed nothing in it until then.
- **Eight calls run at once.**
- **The bucket's name** is in `rdk-managed/terraform/environments/<environment>.tfvars.json`. The apps are in `published_apps` in `rdk-managed/pipeline/environments.json`.

### Content-Type

The type is from a list of rdk's own, by the end of the name: html, js, mjs, css, json, webmanifest, svg, png, jpg, jpeg, webp, avif, gif, ico, woff2, woff, wasm, txt, xml, pdf and
map. Any other file is `application/octet-stream`, with a warning. Types that begin with `text/` say that they are UTF-8.

The build lets through only names of letters, digits and `_.@+-`. The script takes any name, as somebody else's file can have one.

## Settings

An app's build is the same for every environment. What differs is one JSON file, its settings. `app-settings.sh <environment> <directory>` gets those of each app and checks them.
`plan.sh` and `apply.sh` run it before they start Terraform, so a pull request fails if a deployment could not have the settings. `publish.sh --settings <directory>` publishes what
was checked. Without that option, as on a laptop, it runs `app-settings.sh` itself first.

### The download

With curl, over https only, and with no login, no header and no `.curlrc` of ours. A redirect is refused. Each try has 10 seconds, and there are three. An answer such as 404 is not tried
again. More than 64 KB is refused, also if the server does not say the size first.

### The checks

- **The answer is one JSON object.** It has at most 250 levels, as `jq` can't write much more. It is brought into one form (`jq -S -c`), and everything after that looks at this form.
- **An address has to be plain.** What is taken for one: a text with `://` in it, or that begins with `//`, or with `javascript:`, `data:`, `vbscript:`, `blob:`, `http:`, `https:`, `ws:` or `wss:`. As in a
  browser, capital letters, spaces before it, line breaks in it, and `\` for `/` make no difference. A plain address is `https://` or `wss://`, a host in small letters, a port if there is one, and a path of letters, digits and
  `. _ ~ @ + = -`. No part of the path is `.` or `..`. `rdk apply` holds the definition to the same rule, and a test compares the two.
- **It has to be under an allowed one:** the same scheme, host and port, and the same path or one below it. `/v1` allows `/v1/x`, and not `/v10`. A `/` at the end and the port 443 make no difference.
- **The name of a field may not have an address in it.**
- **Every field of `typescript/<app>/settings.sample.json` is there,** with a value of the same type, and an address where the sample has one. An item of a list has to be like one of those in the sample's list. An empty list in the sample takes any. Other
  fields are fine, and are published.
- **The marks in `index.html` can be filled in.**

A message has the names of up to five fields and the rule, and never a value. All that comes from the answer is written as printable ASCII, with `\u001b` and the like for the rest, and without `##[` or a
backtick. So it can give no command to GitHub or a terminal, and no Markdown to a comment.

### The marks

| Mark | Becomes |
| --- | --- |
| `{{settings_file}}` | `/settings.<hash>.json`, with the first 16 characters of the file's SHA-256 |
| `{{settings.a.b}}` | The value of that field |

An address becomes its origin: its scheme, host and port. A browser's rule with a path such as `/v1` would not allow `/v1/threads`. A list becomes its items with spaces between, each once. Text that is
no address may have only letters, digits, `.`, `-` and `_`. Anything else stops the deployment.

The build leaves the marks as they are, in the `content` of a `meta` element at least. If one is lost, `typescript.sh build` stops. `ts-lint` refuses any other `{{`, and a mark that the sample cannot fill in. In an app
without settings it refuses only what begins with `{{settings`.

### The sample

It is the user's file, with invented values. `rdk apply` writes `{}` with a new app. It never adds a file to an app that is there, and reports `app-sample-missing`. `typescript.sh dev` serves the
sample at `/settings.sample.json`, fills in the marks from it, and looks once a second whether it changed. If it cannot be used, the page stays as it was.

### What changed

The roles may not read what is in the bucket, so Terraform's state keeps the last settings, in `terraform_data.app_settings_<app>`. Its input is the variable `app_settings`, from a file that `app-settings.sh` writes:
for each app, the name of each field, such as `login.scopes[0]`, and its value as escaped JSON. The summary of the plan and the log of the deployment say what is added, changed or removed.

- **The variable's default is empty,** so a plan by hand works without it. An apply by hand without it makes Terraform forget the last settings, and the next one shows them all as new.
- **They are not marked as sensitive,** as every visitor gets them.
- **If Terraform is applied and the publishing fails,** the next plan shows no change. The next deployment publishes them all the same.

## Going back

Revert the commit in a pull request, and merge it. The pipeline builds the app as it was and publishes it like any other version.

## On a laptop

`publish.sh` works there too, after `typescript.sh build`, with the AWS login that is active. It has to be for the environment's account. In a
repository with more than one deployment file, `--deployment <host>/<owner>/<repository>` says which. It is written for bash 3.2, which macOS has.

## What was tested

- **The script, with an imitation of S3** that knows only the three calls: each rule above, a failure at each step, and names with spaces and other alphabets.
- **The script with the real AWS CLI,** and a server on the same computer with 4,200 objects.
- **`rdk apply`,** with each rule that it refuses.
- **The settings,** with the real curl and a server with a certificate of its own: each answer that is refused, some hundred addresses, each type, and text that tries to give commands.
- **The marks,** with the real build and the real `dev`.
- **What changed,** with the real Terraform and a state in a file.
- **AWS, on 30 December 2026,** in dev and prod, as the pipeline's own roles, from a computer, with an API in place of core:
  - a first deployment, a second version, and going back to the first
  - each file's type and `Cache-Control` through the CDN, which gave the new version about a second after its upload, asked from Sydney
  - a stop at a file of somebody else, with the bucket left as it was
  - deleting a file of an older version when its days were over, by giving it an older mark
  - the roles can't read a file of the bucket, and needed no new permissions
  - each environment's own settings beside the same JavaScript, and the page's marks filled in
  - settings with an address that isn't allowed, which stopped the plan, and the deployment before Terraform, with the bucket left as it was
  - the next plan shows no change, and the apply role can remove everything.

**Not tested:** the limit of 250 levels in AWS, as it came after that test, the pipeline on GitHub, which passes the built files from job to job, a browser's own cache, and other places of the CDN than Sydney.

## Left for later

- A list of the files that were built, for a service worker.
- Other files in the bucket of an app.
