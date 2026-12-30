- **rdk can make a dashboard of the project, and an administrator has to run `bootstrap.sh` again in every account**, whether or not you use this. Until then every apply stops before it changes anything, and a plan warns. The new roles can read, write and delete CloudWatch dashboards with the names of the project and environment. Nothing that is deployed changes.

  A new kind of file, `kind: dashboard`, has only a name and a description. It makes one page in the CloudWatch console in every environment: the project's alarms, those that are on first, and below them graphs of its APIs, functions, queues and tables for the last 24 hours. What you add to the project later is on the page after the same deployment. It has names and numbers only, and nothing of a log. The project's README in `rdk-managed/` says what the page is called and how to open it.

  A dashboard that exists already is never taken over: the plan of a pull request and a deployment both stop if AWS has one with that name, and say to find out whose it is. So the pull request that adds the definition also needs the new roles for its plan.

  A project can have one. AWS charges US$3 a month for each dashboard, so for each environment, but for the first three of an AWS organisation, if each has 50 metrics or fewer.
