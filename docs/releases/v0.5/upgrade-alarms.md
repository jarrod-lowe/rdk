- **The deploy roles may make alarms, and there is a topic for them to go to, so an administrator has to run `bootstrap.sh` again in every account.** Until then every apply stops before it changes anything, and a plan warns. The new roles can make CloudWatch alarms with the project's names and tags, which may only send to SNS topics. Both roles can read those alarms, and see how many get what is sent to the topic, but not who.

  `bootstrap.sh` also makes an SNS topic, `rdk-alarms`, with a stack of its own, in each account and region where an environment sends its alarms there. That is the default. To send them to a topic that you have, set `alarm_topic` in the deployment file.

  Nobody gets the alarms until someone subscribes to the topic. `bootstrap.sh` shows how, and so does "Who gets the alarms" in each account's README. The pipeline warns while the topic has no confirmed subscriber.
