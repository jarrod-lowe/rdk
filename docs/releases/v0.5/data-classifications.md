- **You can classify the data of a project, and rdk tags everything with it.** A new kind of file, `kind: policy/data-classification`, names your classifications, such as `internal` and `protected`. Everything that handles data then has to say which it is prepared to handle, with the new field `data_classification`. The goal is to stop people from leaking data by accident. It is not a guarantee against a determined bad actor.

  `rdk apply` refuses a definition that handles data and has none. The same policy can make that a warning, or ignore it, for the project, for a kind, or for one definition with a reason. The generated README lists what has which classification, and where you are less strict. `rdk explain` shows them too.

  What rdk makes in AWS gets the tag `rdk:classification`, which is `none` for what handles no data. The traces of a function get the annotation `rdk_classification`, which X-Ray can search.

  rdk compares the two ends of each connection, and of each call of an API. Data may go only to its own classification, or to one that it `can_become`. Otherwise `rdk apply` refuses it, as `not_allowed`. It warns if a bucket, a table or a vector bucket then keeps data under a higher classification (`upgraded`). What everyone gets, from a `cdn` or an open call, needs a classification with `may_be_public: true` (`open_to_everyone`). Where less sensitive data goes along a connection than its sender handles, the connection says so, with `data_classification`, `classification_lowered_from` and `classification_reason`. A function says it of its result under `$output`, and a call of an API with `x-rdk-data-classification` and its two companions. The generated README lists each of these with its reason.

  Shared policies (`external-policies`) can have classifications and levels too, but no exceptions. For the same scope, your own level comes before a shared one.

  Nothing that is deployed changes until you add such a policy, and no bootstrap is needed. The deployment after that changes the tags of everything once, in place, and the code of every function.
