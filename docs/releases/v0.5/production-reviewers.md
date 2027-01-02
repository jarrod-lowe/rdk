- **A pull request says if production will be refused.** The pipeline does not deploy to production if the deployment file lists `reviewers` and GitHub has none, and until now one found out only after the merge. Now the comment with production's plan says so at the top. It also says if GitHub has other reviewers than the file, and who, or that it could not look.

  These are warnings. A new kind, `policy/pull-request`, can have them fail the pull request: `missing_reviewers: { prod: fail }` and `different_reviewers: { prod: fail }`.

  What is deployed does not change, and no bootstrap is needed. The generated workflow gives the plan job one more permission on GitHub, `actions: read`, with which it can read the repository's environments, runs, logs and artifacts, and change none.
