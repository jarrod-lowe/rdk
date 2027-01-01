- **You can classify the data of a project, and rdk sees to it that it does not go where it may not be.** A new kind of file, `kind: policy/data-classification`, names your classifications, such as `internal` and `protected`, with the rules of each. Everything that handles data then has to say which it is prepared to handle, with the new field `data_classification`. The goal is to stop people from leaking data by accident. It is not a guarantee against a determined bad actor.

  A classification says in which AWS `regions` its data may be, or `anywhere`. It can also say what the data `can_become`, whether it `may_be_public`, the least `encryption`, the `minimum_tls`, and the `maximum_log_retention_days`. An upgrade may not loosen any of these.

  `rdk apply` reports what does not fit, and names the files. It refuses a definition that handles data and has no classification (`not_classified`). It compares the two ends of each connection, and of each call of an API: data may go only to its own classification, or to one that it can become (`not_allowed`). What everyone gets, from a `cdn` or an open call, has to be data that may be public (`open_to_everyone`). In each environment it looks at the Region (`outside_regions`), the oldest version of TLS (`tls_too_old`) and the logs (`logs_kept_too_long`). It only warns if a bucket, a table or a vector bucket keeps data under a higher classification (`upgraded`).

  What rdk makes in AWS gets the tag `rdk:classification`, which is `rdk:none` for what handles no data. What takes events from a bus to a queue does not get it, and the queue does. The traces of a function get the annotation `rdk_classification`, which X-Ray can search. A function that gets a table's events has no traces, so you cannot find it in this way.

  Where less sensitive data goes along a connection than its sender handles, the connection says so, with `data_classification`, `classification_lowered_from` and `classification_reason`. A function says it of its result under `$output`, and a call of an API with `x-rdk-data-classification` and its two companions.

  The same policy can make each finding an error, a warning or nothing, for the project, for a kind, or for one definition with a reason. An exception for `outside_regions` lists the Regions that it accepts. Shared policies (`external-policies`) can have classifications and levels too, but no exceptions. For the same scope, your own level comes before a shared one.

  AWS holds functions to it too. If the classification of a function lists Regions, its role is denied calls to AWS in any other, apart from its models and AWS's global services. Terraform checks the Regions of a cross-Region model, as only AWS knows them. Calls to the open internet are not stopped.

  The generated README lists what has which classification, where its data is, each statement and exception with its reason, where you are less strict, and what rdk cannot check. `rdk explain` shows the classifications too.

  Nothing that is deployed changes until you add such a policy, and no bootstrap is needed. The deployment after that changes the tags of everything once, in place, and the code of every function. Its plan shows the policies of a few roles as "known after apply", which come out as they were. Each function whose classification lists Regions gets one more policy in its role.
