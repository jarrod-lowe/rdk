- **A new `policy/audit` sends a full report of your project to a system of your own, which can refuse a deployment before anything changes.** The policy names an `https://` address, and can be shared by `external-policies`. The pipeline asks that system on each pull request, where the plan is still shown, and before each deployment, for production after the approval. After the deployment it says how that went. The system's messages are on the run and in its summary.

  `when_unanswered` says what happens without an answer: by default production stops, and other environments go on with a warning. `wait_seconds` says how long to wait, and is 120 by default. rdk makes no such system: "Write a receiver" in the README says what one has to do, and how it checks GitHub's token.

  Without the policy nothing is sent, and the pipeline does not change. The roles in AWS need nothing new, so there is no bootstrap.
