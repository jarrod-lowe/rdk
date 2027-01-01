- **rdk can make encryption keys of your own, and an administrator has to run `bootstrap.sh` again in every account**, whether or not you use this. Until then every apply stops before it changes anything, and a plan warns. The new roles can make keys in AWS KMS, and delete those of the project that are no longer protected. They cannot decrypt with one directly. Nothing that is deployed gets another key by itself.

  A new kind of file, `kind: encryption-key`, makes a key in each environment. A bucket, a table, a queue or an event bus uses it with `encryption_key: <name>`, and what is connected to it gets the use of the key with that. Old files of a bucket keep what they have, and the README says how to move them. When you change a key, put the one before in `old_encryption_keys`, so that what is connected can still read what it encrypted. Secrets, vector buckets, user pools and step functions cannot have a key of yours yet. Logs and Terraform's state keep a key of AWS's.

  A key costs US$1 a month in each environment, and up to US$3 after two rotations. Keys rotate once a year, which a `policy/encryption-key` can change. An administrator can turn a key off, which closes all that uses it, and a deployment leaves that as it is.

  A deployment cannot delete a key until you have deployed `deletion_protection: false`, and AWS then keeps it for 30 days. After that, all that it encrypted is lost for good. The plan in the pull request warns of keys that would go, and of protection that is turned off.

  In `policy/data-classification`, `encryption` can now be `own-key`. A store of such data that has no key of yours is a new finding, `encryption_too_weak`. A key can be kept to some classifications with `allowed_data_classifications`.

  rdk's part of the permissions boundary is 91 characters longer, and the roles' template 3,693 bytes. A repository whose modules ask for a lot in `access` or `permissions` may now have too much: `rdk apply` then says so, and by how much.
