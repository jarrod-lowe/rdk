- **The tests after a deployment can log in, and an administrator has to run `bootstrap.sh` again in every account**, whether or not you use this. Until then every apply stops before it changes anything, and a plan warns. The new roles can add, list and delete the secrets of apps in the project's own user pools. A list never shows a secret, and the apps that people use have none. Nothing that is deployed changes.

  A `user-pool` can have `test_logins`: apps that log in as themselves, with no person. A `deploy-tests` connects to one with `people: [{ test_login: tester }]`, and can then name calls that take a login token. `rdk apply` writes a test that expects a refusal without a login, and for a call that only reads also one that logs in. An API that takes the pool's logins takes its test logins too, with the same check of the scope.

  The default policy has test logins in every environment but production. There the app does not exist, and tests that log in are skipped. `policy/user-pool` can change that with `allow_test_logins`, by type of environment.

  No secret that works is kept. Cognito gives each new test login a first one, which is in Terraform's state, so the pipeline replaces it straight after the apply. If you apply by hand, run `rdk-managed/pipeline/replace-secrets.sh <environment>` afterwards. Each run of the tests makes a secret, gets a token and deletes the secret. Cognito charges less than a US cent for each token, one for each test login and run.

  rdk's part of the permissions boundary is 376 characters longer. A repository whose modules ask for a lot in `access` may now have too much: `rdk apply` then says so, and by how much.
