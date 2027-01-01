- **The weekly run says when shared policies have a newer version.** In a project with `kind: external-policies`, `rdk-security.yml` has a new job, `policy-versions`. It opens an issue while a source has a tag with a higher version than the definition names, with the steps to take it, and closes the issue when you have. There is one issue for all sources. For a private repository it only warns that it cannot look, and it never fails because of GitHub.

  What is deployed does not change, and no bootstrap is needed. A project without such a definition gets no new job.
