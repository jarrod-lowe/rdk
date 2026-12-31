- **A queue can get events from an event bus.** Under `connections`, a `queue` names an `event-bus`, the `events` that it wants, and a `filter` on what is in them. AWS does the tests, so your function runs only for events that pass. `m.Body` is the event, and the code also has `m.Event`, `m.Change`, `m.EventID` and `m.HappenedAt`. These are empty in any other message, and code that is there does not change. `rdk apply` refuses an event that no table sends, and a filter on a field that the event does not have.

  The queue's function, if it has one, is in a connection of its own in the same list. Its `retry_policy` and `alarm_policy` are of a `policy/queue`, and those of the connection to the bus are of a `policy/event-bus`.

  For each such queue rdk makes a role for EventBridge, which can only send to that queue, a queue for the records of events that could not be delivered, and two alarms. They cost US$0.20 a month, and go to your `alarm_topic`. `rdk-managed/README.md` says how to send such an event again. A `policy/event-bus` can change how long AWS tries, and when the alarms go off.

  A queue without such a connection does not change, and there is no new bootstrap beside the one for event buses.
