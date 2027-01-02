# Where alarms go, as a policy

**Status:** approved on 1 January 2027 (DD-85), and built. The live test passed on the same day.

A `policy/alarms` can name the SNS topic that alarms go to. Repositories that share the policy then need no `alarm_topic` of their
own, and a move to another topic is one change in the shared policy.

## Using it

The shared repository names one or more places, and says which one holds:

```yaml
# rdk/alarms.yaml, in github.com/acme/rdk-policies
kind: policy/alarms
name: alarms
description: Where all our alarms go
places:
  on-call:
    topic: { default: on-call, dev: dev-alarms }
    account: { default: "111111111111" }
defaults:
  place: { default: on-call }
```

A repository takes it with `kind: external-policies`, as for any shared policy (DD-79). A policy in the repository itself works the same way.

- **`topic` is the topic's name.** rdk makes the ARN from it. The Region is always the environment's own, as CloudWatch can send only to a
  topic in the alarm's Region. An organisation with environments in two Regions makes a topic of that name in each.
- **`account` is optional.** Without it, the topic is in the environment's own account. So each account can have its own `on-call`, and the policy has no account number.
- **Each needs a value for every type of environment,** as in every entry of a policy.
- **`send` stays as it is,** and a policy may now have `send`, a place, or both.
- **rdk still makes no topic** (DD-58). Its owner makes it, and lets CloudWatch in each account publish to it.

## Which place holds

For each environment, the first of these that says something:

1. `alarm_topic` in the deployment file
2. the default place in the repository's own policy
3. the default place in a shared policy

If none does, and the environment has alarms that send, `rdk apply` stops, and its message also shows how to name a place in a policy.

| Case | What happens |
| --- | --- |
| Only the shared policy names a place | It is used |
| The deployment file has `alarm_topic` too | `alarm_topic` is used. `rdk explain` says which shared place it is in place of |
| `send` is false for that type of environment | No topic is needed, and none is taken from a policy |
| Two sources give a default place for the same type | An error, as for every shared default, unless the repository's own policy gives one |
| A default names a place that no policy has | An error that lists the places there are |

Every `alarm_topic` from before works as it did.

## Two choices

**A repository may choose another place, and rdk shows it.** This is the rule for all shared defaults. A repository can always remove its shared
source, so rdk cannot hold it to a place. An audit report (DD-88) can list every repository that differs.

**A policy may hold an account number,** where the topic is in a central account. It is in the shared repository and in the copies that each
repository commits. It is no more public than `alarm_topic`, which has it in each deployment file.

## Changing the place later

1. Someone changes the shared policy and tags a new version.
2. The weekly run opens an issue in each repository that uses it. For a private source it only warns.
3. Each repository raises the version, runs `rdk fetch` and `rdk apply`, and merges. Its alarms then go to the new topic.

The alarms need no new permissions. But the pipeline's check that someone is subscribed may read only the topic that was named when
`bootstrap.sh` last ran. Until an administrator runs it again, the pipeline says that it could not check, and warns
that the roles stack is out of date. Neither stops a deployment.

## How it is built

| What | How |
| --- | --- |
| The fields | `policy.PlaceField` describes a place as an entry of a policy, and `internal/settings` reads `places` and the default with the code for every other entry |
| The place of a type of environment | `settings.Table.AlarmPlaces`: all that are named, the one that holds first |
| The topic | `giveAlarmTopics` in `internal/apply` fills in the ARN for each environment without an `alarm_topic`, before anything is generated |
| `rdk explain` | A row, `alarm.topic`, for anything with alarms. With several deployment files there is one row for each |
| The generated README | What policies say, for each environment. It is the same for every deployment, so it cannot say what a deployment file names instead |
| Deploy roles | No change |

## Testing

Tests cover the order, each error and the ARNs, in other Regions and partitions too. The golden project `shared-policies` takes its topic from a
shared policy, with one environment that names another.

**Not included:** alarms that go to different places by how urgent they are (B29), and places for anything but alarms. (A `policy/audit` has them now: DD-88.)
