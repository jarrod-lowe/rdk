- **rdk no longer makes a topic for alarms: each environment names its own, and an administrator should run `bootstrap.sh` again in every account.** `rdk apply` stops if an environment has alarms and no `alarm_topic` in the deployment file. A function, an API or a queue with a function has alarms. This change alone doesn't stop the pipeline until then, but others in this release do. Without the bootstrap it warns that the roles are behind, and says that it could not read a topic of your own, so it cannot tell you if nobody gets the alarms.

  If you have the topic `rdk-alarms`, which rdk made before, do this in order:

  1. For each environment, name a topic of your own as `alarm_topic` in the deployment file. "Get the alarms" in the README has the commands to make one. Subscribe to it, or nobody gets the alarms. To keep the old topic and its subscribers, name that instead: `arn:aws:sns:<region>:<account number>:rdk-alarms`. To have no messages, use a `policy/alarms` with `send`.
  2. Run `rdk apply`, commit, and open a pull request.
  3. An administrator runs `bootstrap.sh` in each account, best shortly before you merge. It leaves the old topic, as your alarms still send to it, and lists them.
  4. Merge. The deployment changes where each alarm sends its messages, and nothing else.
  5. Once every rdk project in the account has done this, an administrator runs `bootstrap.sh` again, in a terminal. It asks whether to delete `rdk-alarms`, and says how many subscribers it has. It never deletes a topic that an alarm still sends to, that the deployment names, or that is not as rdk made it.

  A missing topic no longer stops a deployment: the pipeline warns, as it does when nobody has subscribed. It can now count the subscribers of a topic of your own.
