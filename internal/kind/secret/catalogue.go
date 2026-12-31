package secret

// catalogueText is the start of the README's section, whose definitions follow.
const catalogueText = "Each is in AWS Secrets Manager, and is made empty. An administrator gives it a value in each\n" +
	"environment, on their own computer:\n\n" +
	"```sh\n" +
	"rdk-managed/pipeline/secret.sh set <environment> <secret>           # asks for the value\n" +
	"rdk-managed/pipeline/secret.sh status <environment> <secret>        # whether there is one, and since when\n" +
	"rdk-managed/pipeline/secret.sh end-previous <environment> <secret>  # takes the old one out of use\n" +
	"rdk-managed/pipeline/secret.sh undo <environment> <secret>          # makes the old one current again\n" +
	"```\n\n" +
	"No command shows a value. After `set`, the functions have the new value within five minutes, and the old one\n" +
	"beside it until `end-previous`. A second `set` ends the older of the two. Before an old value ends, whatever\n" +
	"was made with it, such as a signature, has to be out of use.\n\n" +
	"A deployment cannot delete a secret while it has deletion protection. To delete one, set\n" +
	"`deletion_protection: false` and deploy, and then remove the definition and its connections, and deploy again.\n" +
	"AWS keeps the secret for 30 more days, without cost, and an administrator can restore it. Nothing new can\n" +
	"have its name in that time, so to put the definition back fails until someone restores the secret and gives it\n" +
	"back to Terraform, or deletes it for good. rdk's own README says how."
