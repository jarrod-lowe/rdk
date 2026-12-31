package queue

// catalogueText is the start of the README's section, whose definitions follow.
const catalogueText = "A queue with a function gives it each message, and a method of the function's Handler gets it. If the\n" +
	"method returns an error, the message waits, and is tried again. The waits, and so the number of tries, are\n" +
	"the policy's (`retry.waits_seconds`). After the last try the message goes to a second queue, whose name\n" +
	"ends in `-set-aside`. The function's log says why, and never what is in the message. SQS deletes a\n" +
	"message 14 days after it was sent, from either queue.\n\n" +
	"A queue can have a delay (`delay.delay_seconds`), which each new message waits before its first try. A\n" +
	"changed delay is only for messages that are sent after the change.\n\n" +
	"To send set-aside messages back, once their cause is fixed, an administrator can:\n\n" +
	"1. In the SQS console, choose the set-aside queue, and then **Start DLQ redrive**.\n" +
	"2. Choose **Redrive to source queue(s)**, and then **Redrive messages**.\n\n" +
	"Or with the AWS CLI, and the ARN of the set-aside queue:\n\n" +
	"```sh\n" +
	"aws sqs start-message-move-task --source-arn <the set-aside queue's ARN>\n" +
	"```\n\n" +
	"Each message then gets all its tries again. rdk's own roles can do neither.\n\n" +
	"A deployment cannot delete a queue while it has deletion protection. To delete one, set\n" +
	"`deletion_protection: false` and deploy, and then remove the definition and deploy again. All its messages\n" +
	"go with it. To take the function away from a queue deletes its set-aside queue, so that needs the same first\n" +
	"step. If you remove the definition without it, the deployment fails: both queues and their messages stay, but\n" +
	"the function may not get them any more. Put the definition back, and deploy."
