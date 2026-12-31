- **rdk can make an event bus, and an administrator has to run `bootstrap.sh` again in every account**, whether or not you use this. Until then every apply stops before it changes anything, and a plan warns. The new roles can make event buses of Amazon EventBridge, and what will take events from them to queues. They can neither send an event nor read one. Nothing else that is deployed changes.

  A new kind of file, `kind: event-bus`, makes a bus that keeps each event for 14 days. Another new kind, `policy/event-bus`, can change that by type of environment. **Nothing in rdk sends to a bus or listens to one yet.** That comes in later releases, with tables that send events and queues that get them. The permissions for those are in the new roles already, so they need no bootstrap of their own.

  A deployment cannot delete a bus until you have deployed `deletion_protection: false`. The plan in the pull request warns of buses that would go, and of protection that is turned off.

  The roles now also let a module of your own make such buses with the project's names and tags, without `permissions`, and give EventBridge a role.

  rdk's part of the permissions boundary is 384 characters longer, which leaves 749 for the `access` of your own modules. A repository whose modules ask for a lot there may now have too much: `rdk apply` then says so, and by how much.
