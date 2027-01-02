- **How long logs are kept is now in a policy of its own, and you have to edit what has `log_retention_days`.** That is a `lambda`, an `http-api`, or the `defaults` of a `policy/lambda` or a `policy/http-api`. Until the edit, `rdk apply` refuses the file, and shows the lines to write. A project that never set it has nothing to do. No bootstrap is needed.

  A new kind, `policy/logs`, has named entries with `keep_days`, and a default by type of environment. A definition that differs names an entry under `connections`: `$logs: [{ log_policy: brief }]`. Write the same number of days as before, as a lower one deletes the older lines. Functions and APIs now share one default, so if yours had different ones, make two entries and have your APIs name theirs.

  **The default now holds for every log that a definition makes.** So `express` step functions, tables that send events, `scheduled-tests` and rdk's function for the numbers of CDNs follow it too, where they always kept 30 days. If yours is shorter, the next deployment deletes their older lines. The plan in the pull request warns of that.

  **You can choose what is logged.** `lowest_level` in the same entry is `debug`, `info`, `warn` or `error`, for functions. Without it a function logs from `info` up, as before. It is for what your code logs with `slog` or `log`. At `warn` and `error`, what other code writes by itself stays, and so does the text of a crash. If you raise it, an alarm of your own on a line below that level goes quiet.

  **You can turn traces off.** Another new kind, `policy/traces`, has entries with `record`, which a function names with `$traces: [{ trace_policy: never }]`. Then no trace is stored, whatever its code does.

  **Logs and traces can have a classification of their own,** if your project has data classifications. Under `$logs` and `$traces`, write `data_classification`, `classification_lowered_from` and `classification_reason`, as on other connections. A classification can also have `maximum_trace_retention_days`. AWS keeps traces for 30 days, so with fewer there, `rdk apply` refuses traces of that data (`traces_kept_too_long`).

  The next deployment changes each function once, in place. Each gets the variables `RDK_LOWEST_LEVEL` and `RDK_RECORD_TRACES`, which take up to 43 of the 4,096 bytes that a function's variables may have, and its role gets a small policy called `traces`. Traces are recorded as before unless you say otherwise. The README has more under "Logs and traces".
