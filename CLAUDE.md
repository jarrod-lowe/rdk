# Working on rdk

## Pull requests

- A pull request stays in **draft until it is tested**. If it can affect
  deployment (generated Terraform, the pipeline, bootstrap or permissions), that
  includes a live test in the Sandbox account. Put the results, and anything not
  tested, in the description.
- Do not mark a pull request ready, or suggest merging it, before then.
- If Codex does not review a draft by itself, ask it with an `@codex review`
  comment.
