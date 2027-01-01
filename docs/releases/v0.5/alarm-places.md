- **A `policy/alarms` can say where alarms go, so that several environments or repositories need not each name a topic.** It has `places`, each with the name of an SNS `topic` and, if the topic is in a central account, its `account` number. `defaults: { place: { default: on-call } }` says which one holds. With a policy that is shared by `external-policies`, an organisation names its topic once. The Region is always the environment's own. rdk still makes no topic.

  An `alarm_topic` in the deployment file comes first, then a place in your own policies, then a shared one. `rdk explain` shows where the alarms of a function go, and which file says so. `send` is no longer required in a `policy/alarms`.

  Nothing that is deployed changes unless you use it, and no edit is needed. If you change where alarms go, have an administrator run `bootstrap.sh` again, so that the pipeline can check that someone is subscribed.
