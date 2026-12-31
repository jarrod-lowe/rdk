- **rdk can start things at set times, and an administrator has to run `bootstrap.sh` again in every account**, whether or not you use this. Until then every apply stops before it changes anything, and a plan warns. The new roles can make schedules of Amazon EventBridge Scheduler, with the project's names. Nothing else that is deployed changes, but for two more graphs on a `kind: dashboard`.

  A new kind of file, `kind: schedule`, runs at a time of the day in a time zone that you name, on all days or some, or every so many minutes or hours. Under `connections` it names what starts: a queue, which gets a message that you write, or a function, which gets a method for each schedule. `enabled` can switch it off by type of environment.

  **A schedule that starts a function directly gets a warning,** as a run that fails three times is lost. To keep each run, connect the schedule to a queue. A time that the clocks skip when summer time starts is refused, as AWS would not run it on that day.

  There is one alarm for each definition, for starts that AWS could not make. Another new kind, `policy/schedule`, can change its limit by type of environment.

  The roles now also let a module of your own make schedules with the project's names, without `permissions`. Every line of `roles.yaml` looks different, as it is indented less, which makes room for what your modules ask for.
