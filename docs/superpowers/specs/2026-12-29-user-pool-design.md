# R9: user pool design (DD-42)

**Status:** approved on 29 December 2026, built, and tried in AWS: [the live test](#the-live-test) says what was, and what not. It builds on the `http-api` kind (DD-39).

`kind: user-pool` makes a Cognito user pool with every setting in jmail's SECURITY.md fixed, so that a project can't weaken its login by accident. People sign in with an email address on Cognito's own pages. Login through other providers is designed here and built later.

## The definition

```yaml
kind: user-pool
name: people
description: Everyone who can use jmail
scopes:
  api: Read and change your own mail
clients:
  cli:
    description: The jmail command
    return_to: [http://localhost:8765/callback]
    log_out_to: [http://localhost:8765/done]
  web:
    description: The web app
    return_to:
      default: [https://test.example.com/callback]
      prod: [https://mail.example.com/callback]
    log_out_to:
      default: [https://test.example.com/]
      prod: [https://mail.example.com/]
```

| Field | Default | What it is |
| --- | --- | --- |
| `scopes` | None. At least one is needed | What a token can be for. The name in the token is `<project>/<scope>`, such as `jmail-core/api`, the same in every environment |
| `clients` | None. 1 to 20, as each needs a look for its login pages and AWS allows 20 | The apps that people log in to |
| `clients.*.return_to` | None. Required | Where the login page may send people back to: `https`, or `http` on this computer. One list, or one for each type of environment |
| `clients.*.log_out_to` | None. Required | The same, after logging out. Every app logs out of Cognito's page after each login |
| `clients.*.scopes` | All of the pool's | The scopes that this app can ask for |
| `login_days` | 30 | How long someone stays logged in. It counts from the login, and using the app doesn't extend it |
| `deletion_protection` | `true` | Whether AWS refuses to delete the pool |

- `policy/user-pool` can give defaults for the last two, by type of environment.
- `return_to` by type of environment extends DD-38, which so far allows that for a function's variables only.
- **No client has a secret.** (Only a [test login](2026-12-30-test-login-design.md) has, since DD-49.) The command line and a web app couldn't keep one. So the pool holds none for a branch to read.

## What is always so

No definition or policy can change these.

| Setting | Value |
| --- | --- |
| Who can join | Only people that an administrator adds. There is no sign-up |
| Signing in | Email address, in any mix of capitals, then a passkey, or a password and an authenticator code |
| MFA | Required. A passkey counts as MFA, and must check the person, by fingerprint, face or PIN |
| Passwords | At least 12 characters, with no rules about which |
| Lost password | An administrator only |
| Access tokens | 15 minutes |
| Refresh tokens | Replaced each time they are used, and can be revoked |
| Browser sessions | Tracked, and never reused: every login is a real one |
| Logins at once | 20 for each person. AWS needs a number, and this is its own default |
| Token scopes | `openid` and the pool's own. Never `aws.cognito.signin.user.admin`, with which a stolen token could add a passkey |
| Issuer | `UPDATED`, as AWS recommends |
| Email and SMS | None is needed. Whoever adds a person can tell AWS not to send an invitation |

Two things can't be changed after the pool is made: that people sign in with an email address, and that capitals don't matter.

## The login address

It is Cognito's own: `<project>-<env>-<name>.auth.<region>.amazoncognito.com`.

- **Passkeys belong to this address.** Another name for the project or the pool would make everyone's passkeys useless, so the pipeline stops a plan that would replace the address of a protected pool. `rdk apply` refuses a new name for the project, as it always has.
- The name is shared with every AWS customer in the Region. If it is taken, the deployment fails and says so.
- A domain of your own can be added later. Everyone then adds their passkeys again.

## How it is made

Terraform's AWS provider has no fields for three settings: passkeys counting as MFA, the issuer and session tracking. It can still make them, as it has a general resource for Amazon's Cloud Control API. The pool and its session settings are made that way, and the rest with ordinary resources. The trial set all of them, read each back from AWS, and showed no changes in a second plan.

- **One resource holds the whole pool.** Cognito resets any setting that an update leaves out, so two resources would undo each other.
- **No change replaces the pool.** AWS lists no property that would. What can't be changed gives an error.
- **A change made by hand to the pool itself doesn't show in a plan.** The general resource compares only what Terraform last sent. Apps, scopes and the address are compared with AWS.
- **When the provider gains the fields,** the pool can move to the ordinary resource without being replaced.
- **A failed first deployment can leave a pool behind** that Terraform doesn't know of, as the trial did. The deployment therefore looks for a second pool of the same name, and stops with its ID and what to do.

## Adding a person and their passkey

This worked in the trial on 29 December 2026 and in the live test, with the settings above.

1. An administrator adds the person by email address, and gives them a temporary password.
2. The person logs in, chooses a password and sets up an authenticator app. The app is needed, as a passkey can only be added after a login, and the first login is by password.
3. Cognito offers to save a passkey, as part of that first login. For another one later, an app opens the pool's page for it. rdk gives its address for each client.
4. From then on, the email address and passkey are enough. AWS's log of the trial shows no code being asked for.

- **The password and authenticator code keep working,** as the way back in for someone who loses their passkey.
- **The page for adding a passkey reuses a browser's login,** although the login page never does. In the trial it offered to save a new passkey 18 minutes after the last login. Whoever uses that browser next could add their own, and get in later from anywhere.

**So each app logs out of Cognito's page as soon as it has its tokens.** In the trial, the passkey page then refused, and sent the browser back with `result=invalid_session`. That page never asks for a login itself, so adding another passkey is three steps in an app: log in, add it, log out of the page.

rdk can't make an app do this. It can make sure that every app is able to, so `log_out_to` is required, and the pool gives the logout address. jmail's command line and web app each have to do it. The app itself stays logged in: in the live test it renewed its tokens twice after the logout.

## Keeping the pool

Deletion protection is on everywhere, but it covers the pool alone. If a definition were removed, Terraform would first delete the apps and the login address, and only then be refused. Nobody could log in, although the pool was still there. **So the pipeline stops a plan that deletes a protected pool or its login address, before anything changes.** A new name for the pool counts, as it replaces the address. A new name for an environment does not: the new environment starts empty, with a new pool, and the old one stays, managed by nothing.

Cognito now has a backup too. Since 18 November 2026, [users, passwords, MFA settings and passkeys can be restored](https://docs.aws.amazon.com/cognito/latest/developerguide/cognito-whats-new.html) to any point in the last day, at no charge. SECURITY.md says that there is none, and can be corrected. It doesn't help if the pool itself is deleted.

## Permissions

| Role | May | On |
| --- | --- | --- |
| Both deploy roles | Read settings | Pools with this project's and environment's tags |
| Both | Never read users, their sessions or a client's secrets (as now). Since DD-49 the apply role can list the IDs of secrets, without the values | Every pool |
| Apply role | Make, change and delete pools, apps, scopes, login pages and the address | The same tags, also in the request that makes a pool |
| Both, and apply for changes | Use the Cloud Control API | Everything, as AWS has no narrower choice. It adds no reach, as it uses the role's own permissions (shown by the live test) |
| A function | Nothing |  |

- **A project's own Terraform is the remaining gap.** If it names `cognito-idp` in `permissions` and makes a client with a secret, any branch can read that secret, from AWS or from Terraform's state. The tags refuse reading another rdk project's pools, as for every service (DD-34), and `rdk apply` warns about this case.
- This is `RolesVersion` 9, so each environment needs a new bootstrap.

## What others get from it

The pool gives its issuer, login address, scopes and client IDs. [R11](2026-12-30-login-tokens-design.md) uses them to check tokens and to tell a function whose data it may use. R12 can publish them. None is secret.

## Other login providers, designed for later

```yaml
# In the pool
providers:
  google:
    type: google
    client_id: { stage: …, prod: … }
    email_from: email
  work:
    type: oidc
    issuer: https://login.example.com
    client_id: { prod: … }
    ask_for: [openid, email]
    email_from: email

# In a policy/user-pool
defaults:
  federation: { default: false, prod: true }
```

- **Off unless a policy says on.** Where it is off, no app offers a provider, so nobody can log in with one.
- **Where it is on, every detail must be there,** or `rdk apply` refuses.
- **The types are Google, OpenID Connect and SAML.** SAML has the address of the provider's metadata, and needs no secret.
- **rdk shows our return address** for each environment, to register with the provider.
- **A provider's secret can't go through Terraform.** Its state would hold it, and any branch can read the state. AWS also returns it to whoever may read the provider's settings. So an administrator runs a script that rdk generates, once for each environment, which asks for the secret and makes the provider in Cognito. Both deploy roles are denied reading it. Terraform only turns the provider on or off for the apps.
- The price of that is that a changed detail, such as the client ID, needs the script again.
- **MFA is then the provider's job,** as SECURITY.md says. Being able to log in still gives nothing without a jmail invite.
- Not known yet: whether turning federation off ends existing logins, or lets them run until they expire.

## The live test

It passed on 29 and 30 December 2026, in one project with two environments, deployed from the session. dev was made, changed and deleted by a copy of the apply role, with the same policies.

1. Every setting was read back from AWS, in both environments. The issuer in a real token is the one that the module gives. (Cloud Control's `ProviderURL` still shows the old form of it, so nothing should use that.)
2. A person logged in, added a passkey, and logged in again with it. After logging out of Cognito's page, the passkey page refused, and the app could still renew its tokens.
3. The copies of both deploy roles were refused another environment's pool and one with no tags, directly and through Cloud Control. They were refused users everywhere, and buckets and roles outside their names through Cloud Control.
4. An app was added, changed and removed, a scope was removed that an app had, and `login_days` and the description changed. The person was still there each time, and each next plan was empty.
5. Removing the definition was stopped before anything changed. The two steps then deleted the pool.
6. A new name for the pool was stopped in the same way.
7. A second pool of the same name stopped a first deployment and a later one, and the message had its ID.

Not tried: the pipeline in GitHub, so neither the real roles' sign-in nor the comment on a failed pull request. Both are covered by tests with made-up answers. A pool that is deleted by hand doesn't stop a plan, as AWS answers "not found" to both roles.

## Left for later

A function that manages users, a domain of your own, the look of the login pages, several scopes for each kind of caller, and building the providers above. [The test login](2026-12-30-test-login-design.md) has been built since.
