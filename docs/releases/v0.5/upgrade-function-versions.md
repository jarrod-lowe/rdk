- **Every function now has numbered versions in AWS, and everything that rdk connects to it calls the name `live`, which points at the newest.** You don't have to change your definitions, and nobody has to run `bootstrap.sh` for this. The next deployment changes every function, and moves each API, queue, schedule, step function and live update to `live`. So callers stay on the old version of a function until the new one is complete.

  The pipeline keeps the newest 10 versions of each function and deletes older ones. `versions_kept` in a `policy/lambda` changes the number by type of environment. In an emergency, an administrator can point `live` at an older version with one command. The README has it, and says what it does not undo.

  **Two things can need your hands:**

  - **Custom Terraform that makes its own `aws_lambda_permission`.** The output `function_arn` now ends in `:live`. Give the permission the two parts separately, or Terraform replaces it in every deployment: `function_name = trimsuffix(var.save_note.function_arn, ":live")` and `qualifier = "live"`. The same goes for anything else there that needs the ARN of the function itself. If the module connects to the function with `profile: invoke`, rdk makes the permission, and there is nothing to do. But that permission is replaced in the upgrade, so AWS can refuse the module's calls for some seconds.
  - **Other projects that use a `function_arn` that you publish.** It changes too. Deploy this project first, and then those.

  To stop a queue by hand, look for its trigger at the alias `live` in the Lambda console. The commands in the README no longer name the function.
