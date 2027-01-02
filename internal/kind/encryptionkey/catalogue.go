package encryptionkey

// catalogueText is the start of the README's section, whose definitions follow.
const catalogueText = "Each is in AWS KMS. What names one with `encryption_key` encrypts its data with it, and what names one under\n" +
	"`$logs` in its connections encrypts its log with it. Everything else has a key of AWS's, and so do all traces and\n" +
	"Terraform's state.\n\n" +
	"An administrator turns a key off in the KMS console, and can turn it on again. All that use it are then closed,\n" +
	"after some minutes. A deployment leaves the switch as it is. Do not leave a key off for long: after 7 days AWS\n" +
	"archives a table without its key, and an event bus delivers nothing, while its events still expire. AWS hides the\n" +
	"lines of a log while their key is off, and gives no error. New lines are kept, and can be read once the key is on\n" +
	"again. That was tried for 11 minutes, and not for days.\n\n" +
	"A deployment cannot delete a key while it has deletion protection. To delete one, set `deletion_protection: false`\n" +
	"and deploy, and then remove the definition and deploy again. AWS keeps it for 30 more days, in which nobody can\n" +
	"use it and an administrator can cancel. **After that, whatever it encrypted is lost for good, backups too.** rdk cannot\n" +
	"see what still uses it: old files of a bucket keep their key, and what is connected can read them for as long as\n" +
	"`old_encryption_keys` of the bucket names it. rdk's own README says how to move them to another key. The lines of a log\n" +
	"keep their key too, until they expire."
