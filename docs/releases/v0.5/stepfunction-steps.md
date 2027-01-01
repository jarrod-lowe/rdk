- **A step of a `kind: stepfunction` can use a table, a bucket, a queue, a vector bucket, an AI model, an API, another step function or a module of your own without a function.** `x-rdk-connection` in the step names it, and the definition connects to it, as a function would. rdk fills in which one it is, and the step's role gets what a function's would. This changes nothing that is deployed until a step uses it, and needs no bootstrap.

  Such a step is tried again like the others, but not after an error that would be the same each time. It never reads a secret, so calls that need one still go through a function.

  **For things that rdk does not manage, a step function has `extra_permissions`:** the IAM statements that AWS asks for. An administrator approves them by running `bootstrap.sh` again, in the accounts of a project that uses them. Such a step can also wait for the end of what it starts.
