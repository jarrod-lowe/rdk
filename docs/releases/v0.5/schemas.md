- **What goes over a connection can have a schema.** Put JSON Schema files in `schemas/`, and name them where data goes to a queue, in the event of a table, for a live updates channel, and for a step of a step function. rdk makes the Go types, in `rdk-managed/schemas`, and both sides use the same one. `rdk apply` checks that they agree, and compares a schedule's `message` and a table's `reshape` with their schema. A queue can also take several schemas, with a method for each. The README has an example.

  **Messages are not checked against their schema** when they are sent or received. A Go type of your own works as before, and nothing that is deployed changes until you name a schema.

  rdk now reads the directory `schemas/` at the top of your repository. If you have one with other files in it, `rdk apply` warns of those or refuses them, so give it another name.
