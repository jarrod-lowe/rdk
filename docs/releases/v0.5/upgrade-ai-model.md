- **A function can use one AI model of Amazon Bedrock and no other, and an administrator has to run `bootstrap.sh` again in every account**, whether or not you use this. Until then every apply stops before it changes anything, and a plan warns. Nothing else that is deployed changes.

  A new kind of file, `kind: ai-model`, names a model, or one of AWS's cross-Region profiles, and a Region if it is not the environment's own. rdk makes an inference profile for it, with the project's tags, so AWS counts what it costs. A function that connects to it gets the profile's ARN and Region. In a function with `limits`, every limit lets it use its models. The README has an example.

  Neither deploy role can call a model. If a definition's `permissions` name `bedrock`, that is now refused to both roles, whatever the statements say.
