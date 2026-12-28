# Working on rdk

## Pull requests

- A pull request stays in **draft until it is tested**. If it can affect
  deployment (generated Terraform, the pipeline, bootstrap or permissions), that
  includes a live test in an AWS account for tests. Put the results, and anything not
  tested, in the description.
- **Track what a live test costs.** Give its project a name of its own, so that the tag
  `rdk:project` tells its costs apart, and put the cost in the description: GitHub
  Actions minutes, and AWS in US$. Count AWS Config's recorded changes too, which are
  most of it and which no tag shows.
- Do not mark a pull request ready, or suggest merging it, before then.
- If Codex does not review a draft by itself, ask it with an `@codex review`
  comment.
- **Release notes:** a change that users of rdk should know about gets a new file of
  its own. `docs/releases/README.md` says where.
