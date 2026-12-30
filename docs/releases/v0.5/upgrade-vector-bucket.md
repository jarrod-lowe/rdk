- **rdk can make S3 vector buckets, for searches by meaning, and an administrator has to run `bootstrap.sh` again in every account**, whether or not you use this. Until then every apply stops before it changes anything, and a plan warns. The new roles can make a vector bucket and delete it, and let functions use the indexes in it. Nothing else that is deployed changes.

  A new kind of file, `kind: vector-bucket`, has only a name and a description. Your functions make the indexes in the bucket, fill them and search them, and a deployment never touches one. AWS charges for what is used, in every environment, and refuses to delete the bucket while it has an index. It has no backups, so keep what the vectors were made from.

  A function that connects to a vector bucket names a profile: `search`, `fill`, `make-indexes`, `delete-indexes` or `list-indexes`. `index` holds it to some indexes, and works in `limits`, so that each caller can search only their own. The README has examples.

  rdk's part of the permissions boundary is 560 characters longer, and its part of the policy for reading 154. A repository whose modules ask for a lot in `access` or `permissions` may now have too much: `rdk apply` then says so, and by how much.
