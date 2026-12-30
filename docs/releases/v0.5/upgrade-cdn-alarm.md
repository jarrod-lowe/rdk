- **Every CDN now gets an alarm, and an administrator has to run `bootstrap.sh` again in every account**, whether or not you have a CDN. Until then every apply stops before it changes anything, and a plan warns. The new roles (`RolesVersion` 32) let the functions that rdk makes read CloudWatch's numbers, and nothing else is new in them.

  The alarm goes off at 5 or more answers in the 500s within 5 minutes, and sends to the environment's `alarm_topic`. **So an environment with a CDN now needs an `alarm_topic` in the deployment file**, or `rdk apply` stops, unless a `policy/alarms` stops its messages. `alarms` in a `policy/cdn` gives other limits, which a CDN asks for with `alarm_policy`.

  CloudFront's numbers are only in `us-east-1`. So the next deployment adds one small function to each environment that has a CDN, with a role and a log, which reads them for the alarms of all its CDNs. If that function does not answer, you get a message too, which says `INSUFFICIENT_DATA`. The CDN itself does not change. Together this costs under US$1 a month for each CDN in each environment.

  A `kind: dashboard` also gets a row for CDNs: visits, and answers in the 500s and in the 400s. Without a CDN, nothing that is deployed changes.

  The alarm does not tell you if nobody can reach the site, as there are no visits to count then.
