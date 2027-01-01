package encryptionkey

// catalogueText is the start of the README's section, whose definitions follow.
const catalogueText = "Each is in AWS KMS. What names one with `encryption_key` encrypts its data with it. Everything else has a key of\n" +
	"AWS's, and so do all logs and Terraform's state.\n\n" +
	"An administrator turns a key off in the KMS console, and can turn it on again. All that use it are then closed,\n" +
	"after some minutes. A deployment leaves the switch as it is. Do not leave a key off for long: after 7 days AWS\n" +
	"archives a table without its key, and an event bus delivers nothing, while its events still expire.\n\n" +
	"A deployment cannot delete a key while it has deletion protection. To delete one, set `deletion_protection: false`\n" +
	"and deploy, and then remove the definition and deploy again. AWS keeps it for 30 more days, in which nobody can\n" +
	"use it and an administrator can cancel. **After that, whatever it encrypted is lost for good, backups too.** rdk cannot\n" +
	"see what still uses it: old files of a bucket keep their key, and what is connected can read them for as long as\n" +
	"`old_encryption_keys` of the bucket names it. rdk's own README says how to move them to another key."
