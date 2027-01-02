- **A schema and its fields can say which data they have.** Write `x-rdk-data-classification: protected` in a schema in `schemas/` or in an API's document, for the whole or for one field. `rdk apply` compares it with what the connection, the API's call, the channel or the step carries, and refuses what may not go there. In Go it is a struct tag, `data_classification:"protected"`. The document that an API publishes doesn't show it.

  **A policy of the new kind `policy/schemas` finds what names no schema.** It makes `no_schema` a warning or an error, for the project, a kind or one definition, and can be shared between repositories. It also finds a sender without a schema whose receiver has one.

  Nothing changes until you use them, in your repository or in AWS. If you name a classification in a schema, code that makes its struct without the names of the fields no longer compiles. `go vet` refuses such code already.
