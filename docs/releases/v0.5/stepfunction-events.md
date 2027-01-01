- **Events can start the jobs of a step function, and its steps can send events.** Under `connections`, a `stepfunction` names an `event-bus`. An entry with `events` starts one job for each event, with the settings that a queue has. The job's input is the event in `data`, with its name, what happened, its ID and the time. An entry with `event` is for an event that the steps send: a step with `x-rdk-event` writes only what is in it, and queues and other step functions get it as they get an event of a table. If the bus does not take the event, the step fails and is tried again.

  For each step function that gets events rdk makes a role for EventBridge, which can only start its jobs, a queue for the records of events that started no job, and two alarms. They cost US$0.20 a month, and go to your `alarm_topic`.

  **`starters` lets something outside the project start jobs:** a rule of EventBridge's, or an IAM role, also one in another account. rdk makes one role for each, which can start jobs of that step function and do nothing else, and which nothing else can use. `rdk-managed/README.md` says which role is for which, in each environment, and what the other owner does with it. No administrator is asked to approve a starter, so look for them when you review a change.

  A step function without these gets nothing new, and there is no new bootstrap.
