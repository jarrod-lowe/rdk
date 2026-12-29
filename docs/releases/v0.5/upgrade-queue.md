- **rdk can make queues, for work that can wait, and an administrator has to run `bootstrap.sh` again in every account**, whether or not you use this. Until then every apply stops before it changes anything, and a plan warns. The new roles can make SQS queues, and connect them to the project's own functions. They cannot send or read messages. Nothing else that is deployed changes.

  A new kind of file, `kind: queue`, gives its messages to a function one at a time. You write one Go method for each queue, with a type of your own for the message. If it returns an error, the message waits and is tried again. After the last try it is set aside in a second queue. A function with a queue has no `input` or `output` of its own, and may have `limits`, which then count for each message. A project with a queue needs one more Go module, which `rdk apply` names.

  The waits are in a policy. The default policy waits 1, 5, 15 and 60 minutes, and another new kind, `policy/queue`, can change that by type of environment.

  A function that connects to a queue with `profile: send` can send to it. A queue can also name rules and roles outside the project that may send, and `kind: published-addresses` can publish its URL and ARN.

  A deployment cannot delete a queue until you have deployed `deletion_protection: false`. The plan in the pull request warns of queues that would go, and of protection that is turned off.

  The roles now also let a module of your own make queues with the project's names and tags, and triggers for the project's functions, without `permissions`.

  rdk's part of the permissions boundary is 386 characters longer, and its part of what both deploy roles may read 415 longer. A repository whose modules ask for a lot in `access` or `permissions` may now have too much: `rdk apply` then says so, and by how much.
