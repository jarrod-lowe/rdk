- **A queue now connects to its function, and you have to edit each `kind: queue` that has one.** Nothing that is deployed changes, nor does your Go code or a `policy/queue`. Until the edit, `rdk apply` refuses the definition, and shows the lines to write.

  Move `function`, `message`, `retry_policy`, `max_concurrent`, `messages_per_call` and `alarm_policy` into a connection, whose name is the function. `connections: { indexer: [{ message: { type: IndexJob }, retry_policy: patient }] }` replaces `function: indexer`, `message: { type: IndexJob }` and `retry_policy: patient`. The other fields stay where they are, and so does a queue without a function.

  A queue has one function at most, as before. The generated README now lists the connection of each queue.
