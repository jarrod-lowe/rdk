# The live-updates kind

**Status:** approved on 30 December 2026 (DD-60), built, and tested in AWS the same day. It builds on queues, for how a kind calls a
function (`2026-12-29-queue-design.md`), login tokens (`2026-12-30-login-tokens-design.md`), limits
(`2026-12-29-limited-credentials-design.md`), published addresses (`2026-12-29-published-addresses-design.md`) and alarms
(`2026-12-29-alarm-design.md`, with DD-58). It covers W15 of jmail-web's requirements. What building changed is at the end.

A new kind, `live-updates`, tells open pages at once that something happened. It uses AWS AppSync Events. Only connected functions can send, and a Go function in the project decides who may listen to what.

## The definition

```yaml
kind: live-updates
name: live
description: Tells open pages which threads changed
user_pool: people
scope: api
function: may-listen
channels:
  changes:
    description: Threads that changed in one account
    values: [account]
    message: { type: Changes }
```

| Field | What it is |
| --- | --- |
| `user_pool` | The project's own pool, whose login tokens are accepted |
| `scope` | The one scope that a token needs, by its name in the pool, as in an `http-api` |
| `function` | The function that decides who may listen. It has no `input` or `output` of its own |
| `channels` | One entry for each kind of update |
| `values` | One to three names. Together they say whose updates these are, such as one account's |
| `message` | The Go type of a message, which you write. It is sent as JSON |

Each definition makes one address, so a page needs one connection for all its channels.

**A function connects in one of two ways:**

```yaml
connections:
  live: [{ profile: send }]      # may send
  # live: [{ profile: address }] # is only told the address, to pass on to a page
```

Both give `LIVE_URL`, `LIVE_HOST` and `LIVE_CHANNELS`, which is how each channel's name starts. `published-addresses` can publish the same three.

## Your code

**The check** is one method for each channel. rdk makes each method's file once, and the first version refuses everyone.

```go
func (h *Handler) Changes(ctx context.Context, l live.Listener[channels.ChangesChannel], caller limits.Limits) (live.Answer, error) {
    if slices.Contains(caller.Accounts(), l.Channel.Account) {
        return live.Allow, nil
    }
    return live.Refuse, nil
}
```

- `l.Login` says who is asking, with the same fields as in an `http-api`: issuer, subject, app and time of login. The code never gets the token.
- `limits:` works as it does for an API's function. For jmail, `from: rows` reads the caller's own `LOGIN#` rows, so the check is only whether the account is among them. `caller` has a method for the list of each such value, here `Accounts`.
- `live.Refuse` is the zero value, so forgetting to answer refuses.
- The function serves only this definition. It can't also be behind an API or a queue.

**Sending** is one method for each channel, which rdk generates, as AWS's Go SDK has none for this:

```go
client, err := live.NewFromConfig(cfg) // once, in New, or for one call with the cfg of a limit
err = client.SendChanges(ctx, account, live.Changes{Threads: ids})
```

You write the type of a message in `handlers/live/`, a package of its own, so that a function that sends has nothing of the one that checks.

- It tries up to three times, within 2.5 seconds in all. It tries again only after an error of AWS's own, a 429 or a fault of the network. In the trial, AWS answered one of 20 sends with an error of its own.
- An error means that the message may not have arrived. The code should usually log it and carry on, as pages catch up by themselves.
- A message can arrive twice, be lost, or come out of order. Whoever writes the page has to cope with that.
- A value with anything but letters, digits and dashes, or over 50 characters, is refused before sending.

## When a page listens

1. The page opens a WebSocket with its login token. AWS checks the token's signature, pool and expiry.
2. The page asks for one channel, such as `/jmail-core-prod-live/changes/<account>`, and sends its token again. AWS checks it again, and calls the function.
3. rdk's code in the function checks that it is an access token with the right scope, and that the channel has exactly the form in the definition.
4. Your method runs, and allows or refuses.
5. The page gets each message sent to that channel, until it stops listening or the connection ends.

| What comes | Who refuses it |
| --- | --- |
| No token, or one that is changed or expired | AWS |
| An ID token, or a token without the scope | rdk's code. AWS accepts both, so such a token can open a connection but hear nothing |
| Any channel with a `*` | rdk's code, always |
| A channel that isn't in the definition | rdk's code |
| Somebody else's account | Your method |
| The function crashes, runs out of time or can't be called | AWS |
| Sending with a login token | AWS, as only AWS roles may send |

**`rdk apply` refuses** a pool or scope that isn't in the project, a function that something else also calls, more than three values, a scope that no client of the pool may ask for, and a name in AWS or of a channel of over 50 characters. That is AWS's limit, which `<project>-<environment>-<name>` has to fit.

## Losing access

**The check runs once, when a page starts listening.** Someone who loses access, signs out or whose token expires keeps getting messages while the connection stays open. AWS ends a connection after 24 hours at most.

rdk documents this and doesn't solve it, as the owner decided on 30 December 2026. The README will say:

- Send only what does little harm if seen late, such as IDs, and never content.
- When someone loses access, change the value in the channel's name. jmail-core plans this.
- A page should close its connection when its user signs out.

## Permissions

Every environment needs a new bootstrap (`RolesVersion` 23). AWS has three kinds of thing here: the API, its namespace (how channel names start) and its data source (the link to the function).

| Who | May | Held by |
| --- | --- | --- |
| Functions connected with `send` | Send to this definition's channels | The namespace's name, in the function's own policy and in the boundary |
| Apply role | Make, change and delete the API | The project's and environment's tags |
| Apply role | Make, change and delete the namespace | Its name and its tags |
| Apply role | Make, change and delete the data source | Its name, `<project>_<environment>_<name>`, as AWS allows no dashes there |
| Apply role | Give AppSync a role to call the function | The project's role path and names, as for Lambda |
| That role | Call the one function | Its own policy. The boundary allows the environment's own functions, by name and tags |
| Plan role | Read these settings | As above |

Neither deploy role may send, listen, or make or list API keys.

**AWS leaves two gaps:**

- **A project's own Terraform could add its own namespace or data source to another project's API**, if it knew that API's ID. It couldn't change or read what is there. AWS doesn't check the API's tags for this, and the live test showed it for both.
- **A function can be held to a definition, but not to one account's channel.** So a function with `limits` can send to every channel of the definition. A wrong value in the code would tell the wrong page, which is one more reason to send only IDs.

## Alarms, logs and cost

- **One default alarm:** AWS answers 5 or more requests to send with an error of its own in 5 minutes. The limit is `errors` in a new `policy/live-updates`. It isn't 1, as for an API, because AWS failed once in 20 sends in the trial and sending tries again. It goes to the topic that the environment names (DD-58).
- **The check has its function's usual alarm** for crashes and timeouts, and for an error that your method returns.
- **AppSync's own log is off.** Its records may include the login token, which nobody has checked. The function's log says that someone was refused and why, without the channel or the person.

AWS charges US$1 for a million operations and US$0.08 for a million connected minutes, with nothing fixed. An operation is a connection, a request to listen, a check, or a message in or out. One page open all day, every day, is about 43,000 minutes a month, or under US$0.01. With 10,000 messages a month to two open pages, the messages cost about US$0.03. The alarm is US$0.10 a month for each environment.

## What the trial measured

The trial `w15p1230` ran in Sydney on 30 December 2026, with a small Python function in place of rdk's Go code. Everything was deleted. It cost about US$0.10, mostly AWS Config's records.

| Question | Result |
| --- | --- |
| Does AWS take the tokens of rdk's user pools? | Yes, to connect and to listen. It takes ID tokens too |
| How fast is a message? | 0.8 seconds in the middle and 1.6 at most, for 19 messages, through this session's proxy |
| How long does starting to listen take? | 0.4 seconds, and 0.9 to 1.2 when the function had to start |
| Does a failed check refuse? | Yes: for a crash, a timeout and a function that can't be called |
| What does `*` do? | `/namespace/*` and a \* after a deeper part reach the function, which has to refuse them. AWS itself refused the others tried, such as `/*` |
| Can another way of writing a channel get round the check? | None of the 28 forms tried received another account's messages |
| Can a listener send? | No, neither over the WebSocket nor over HTTPS |
| Does listening end with the login? | No. Messages still came 162 seconds after the token expired, and 160 seconds after a sign-out everywhere, when the test stopped |
| Do tags hold the roles? | For the API, yes. For data sources and for sending, no, so names do that. AWS's documentation says that tags work for sending |

## The live test

It comes after building, and needs the owner's OK with a price. It has two environments in one account, deployed directly and not through GitHub Actions. It should show that:

1. A message from a connected function reaches the right listener within seconds.
2. Another person's login, another environment's token, an ID token, a missing scope and a `*` are all refused.
3. A listener can't send, and neither can a function without the connection, or test's function to prod.
4. The real apply role makes, changes and deletes it all, and is refused another project's. That includes making an API with tags, which the trial did not try.
5. The next plan has no change.
6. The first call of the Go function is fast enough, at its default memory.

### What it showed

The live test `w15a1230` ran in Sydney on 30 December 2026, with rdk as it was at commit `03ccbeb3`. All 213 checks passed, and everything was deleted.

- **The real apply role** made 41 things in dev and 38 in prod at the first try, changed the API, the namespace and the alarm in place, and deleted
  it all. The next plan was empty each time.
- **Two people** each heard only their own account. Everyone who should be refused was, and none of the 19 of them who tried a channel heard anything.
- **Sending:** 22 of 22 messages arrived, in 0.4 seconds in the middle, from asking the function. After a change, the first took 3 seconds, as the sender
  had to start.
- **Refused:** a function that only knows the address, a function of dev to prod, and a listener that sends.
- **The deploy roles** were refused another project's API, one with no tags, API keys, connecting and sending.
- **The log** had no token, person or channel in it. The function's alarm went off for an error of the method, and not for people who were refused.
- **Listening took 0.5 seconds with a function that runs, and 3 to 4 seconds when it had to start,** at the default 128 MB with `from: rows`.

It cost about US$0.45, of which AWS Config's 130 or so records were US$0.40.

Not covered: rdk's own S3 state and a pipeline on GitHub, as the test deployed from a computer, and the alarm for AWS's own errors, which cannot be made to happen.

## Left for later

- A domain name of our own.
- Sending from another repository.
- A way to cut off a listener, if AWS adds one.
- Code for the page's side. jmail-web needs some, and this design doesn't include it.

## What building changed

- **The generated code** has the names above: the channel's type is in the package `channels`, and the messages in one of their own.
- **An error from your method** goes to AWS as an error with no text of yours, so that the function's alarm counts it. AWS then refuses. Your text is
  in the function's log.
- **`send` is the profile that a connection without one gets.** `deploy-tests` cannot connect to live updates.
- **The boundary now lets a role call the environment's own functions.** The role that AppSync uses has the boundary, as every role of rdk's
  does, and nothing called a function with a role before.
- **AWS's reference has no resource for making an API**, so the apply role has to send the tags. AWS counts them when it checks
  `TagResource` for a new API (measured).
- **`DeployPolicy` has the apply role's statements**, and not `WebPolicy`, whose room is for domain names. The sizes are in DD-60.
- **Two channels, or two values of one, that would have the same name in Go** are refused, and so is a name that Go cannot take for a package.

## Sources

AWS's documentation, read on 30 December 2026:

- [The WebSocket protocol, and the 24 hours](https://docs.aws.amazon.com/appsync/latest/eventapi/event-api-websocket-protocol.html)
- [Who may connect, listen and send](https://docs.aws.amazon.com/appsync/latest/eventapi/configure-event-api-auth.html)
- [Calling a function directly](https://docs.aws.amazon.com/appsync/latest/eventapi/writing-event-handlers.html)
- [Permissions and tags](https://docs.aws.amazon.com/service-authorization/latest/reference/list_appsync.html)
- [Metrics](https://docs.aws.amazon.com/appsync/latest/eventapi/cw-metrics.html)
- [Limits](https://docs.aws.amazon.com/general/latest/gr/appsync.html)
- [Prices](https://aws.amazon.com/appsync/pricing/)
