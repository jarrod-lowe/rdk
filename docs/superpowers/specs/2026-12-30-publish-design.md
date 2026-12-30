# Publishing a web app

**Status:** approved on 30 December 2026 (DD-59), built, and tested in AWS: see [What was tested](#what-was-tested). It builds on
`2026-12-30-typescript-design.md` (DD-52) and `2026-12-30-cdn-design.md` (DD-54), and covers W2 of jmail-web's requirements.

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

`rdk apply` refuses:

| What | Why | Code |
| --- | --- | --- |
| A `bucket` that is not defined, or is no `s3-bucket` | There is nowhere to publish | `reference-resource-unknown`, `reference-kind` |
| Two apps with one bucket | Each would replace the other | `app-bucket-shared` |
| A connection to the bucket that can write, which a connection with no profile can too | It could change the app, and what it writes would be deleted | `app-bucket-written` |
| A retention with `remove_after_days`, for the bucket or a folder, in any type of environment in use | An app that nobody deploys for so long would be gone | `app-bucket-removes` |

`public/assets/` and `public/.rdk/` are refused by `typescript.sh`, in `ts-lint`, `ts-test`, `build` and `dev`, on a laptop as in the pipeline. This is so for an app with no bucket
too, so that a bucket can be added at any time.

## What a deployment does

`rdk-managed/pipeline/publish.sh <environment>` runs in the apply job after `terraform apply`, and never if Terraform failed. The job gets the build as
the artifact `rdk-typescript`, only if there is an app with a bucket. It runs none of the app's code.

For each app:

1. **A bucket where rdk has never published has to be empty.** rdk's mark is an empty object, `.rdk/published`. If there are files and no mark, the script stops. Somebody
   may have put them there on purpose, so the message says to find out, and does not say to delete them. If there is nothing, the mark is written first.
2. **`assets/`,** where every file has a hash in its name: `Cache-Control: public, max-age=31536000, immutable`.
3. **The other files,** which keep their names: `Cache-Control: no-cache`.
4. **`index.html`,** also `no-cache`. This makes the version live. If anything failed before, the old one still is.
5. **The files of older versions,** as below. If this fails, the version is live, and the job fails so that somebody sees it.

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

- **One list, made before the uploads,** serves steps 1 and 5. The AWS CLI gets all its pages.
- **What is refused (`AccessDenied`) is tried again for two minutes.** S3 takes a while to count the tags of a new bucket, and the role is allowed nothing in it until then.
- **Eight calls run at once.**
- **The bucket's name** is in `rdk-managed/terraform/environments/<environment>.tfvars.json`. The apps are in `published_apps` in `rdk-managed/pipeline/environments.json`.

### Content-Type

The type is from a list of rdk's own, by the end of the name: html, js, mjs, css, json, webmanifest, svg, png, jpg, jpeg, webp, avif, gif, ico, woff2, woff, wasm, txt, xml, pdf and
map. Any other file is `application/octet-stream`, with a warning. Types that begin with `text/` say that they are UTF-8.

The build lets through only names of letters, digits and `_.@+-`. The script takes any name, as somebody else's file can have one.

## Going back

Revert the commit in a pull request, and merge it. The pipeline builds the app as it was and publishes it like any other version.

## On a laptop

`publish.sh` works there too, after `typescript.sh build`, with the AWS login that is active. It has to be for the environment's account. In a
repository with more than one deployment file, `--deployment <host>/<owner>/<repository>` says which. It is written for bash 3.2, which macOS has.

## What was tested

- **The script, with an imitation of S3** that knows only the three calls: each rule above, a failure at each step, and names with spaces and other alphabets.
- **The script with the real AWS CLI,** and a server on the same computer with 4,200 objects.
- **`rdk apply`,** with each rule that it refuses.
- **AWS, on 30 December 2026,** in dev and prod, as the pipeline's own roles, from a computer and with the W3 changes in:
  - a first deployment, a second version, and going back to the first
  - each file's type and `Cache-Control` through the CDN, which gave the new version about a second after its upload, asked from Sydney
  - a stop at a file of somebody else, with the bucket left as it was
  - deleting a file of an older version when its days were over, by giving it an older mark
  - the roles can't read a file of the bucket, and needed no new permissions
  - the next plan shows no change, and the apply role can remove everything.

**Not tested:** the pipeline on GitHub, which passes the built files from job to job, a browser's own cache, and other places of the CDN than Sydney.

## Left for later

- Settings of an app that differ between environments (W3).
- A list of the files that were built, for a service worker.
- Other files in the bucket of an app.
