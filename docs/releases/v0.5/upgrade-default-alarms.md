- **rdk now makes alarms for every function, API and queue with a function, and an administrator has to run `bootstrap.sh` again in every account** (`RolesVersion` 13). The next deployment adds them to every environment that you have. Nothing else that is deployed changes, and no definition is needed. In Sydney each alarm costs US$0.10 a month.

  An alarm goes off when a function crashes, runs out of time or returns an error to AWS, when an API gives an answer in the 500s, and when a message is set aside or has waited 15 minutes. It sends one message then, and one when it is over. Each new alarm also sends one that says OK, so expect several after the first deployment. They go to the topic `rdk-alarms`, or to your own `alarm_topic`, and somebody has to subscribe to it.

  A queue whose function has a `timeout_seconds` of 180 or more may now be refused by `rdk apply`, as its alarm would go off while an ordinary message is tried again. The error says what `oldest_minutes` to set.

  `alarms` in a `policy/lambda`, `policy/http-api` or `policy/queue` gives other limits, which a definition asks for with `alarm_policy`. A new kind, `policy/alarms`, can stop the messages by type of environment. Another, `kind: alarms`, makes alarms of your own from what a function logs: how many lines, or a number in them, such as what an AI model costs. The README has examples.
