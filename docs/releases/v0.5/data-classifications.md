- **You can classify the data of a project, and rdk tags everything with it.** A new kind of file, `kind: policy/data-classification`, names your classifications, such as `internal` and `protected`. Everything that handles data then has to say which it is prepared to handle, with the new field `data_classification`. The goal is to stop people from leaking data by accident. It is not a guarantee against a determined bad actor.

  `rdk apply` refuses a definition that handles data and has none. The same policy can make that a warning, or ignore it, for the project, for a kind, or for one definition with a reason. The generated README lists what has which classification, and where you are less strict. `rdk explain` shows them too.

  What rdk makes in AWS gets the tag `rdk:classification`, which is `rdk:none` for what handles no data. What takes events from a bus to a queue does not get it, and the queue does. The traces of a function get the annotation `rdk_classification`, which X-Ray can search. A function that gets a table's events has no traces, so you cannot find it in this way. rdk does not compare the two ends of a connection yet.

  Shared policies (`external-policies`) can have classifications and levels too, but no exceptions. For the same scope, your own level comes before a shared one.

  Nothing that is deployed changes until you add such a policy, and no bootstrap is needed. The deployment after that changes the tags of everything once, in place, and the code of every function. Its plan shows the policies of a few roles as "known after apply", which come out as they were.
