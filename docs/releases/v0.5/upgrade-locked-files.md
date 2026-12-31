- **A bucket can lock its new files, and an administrator has to run `bootstrap.sh` again in every account**, whether or not you use this. Until then every apply stops before it changes anything, and a plan warns. The new roles stop a deployment from deleting a locked file. Nothing else that is deployed changes.

  A lock stops everyone from deleting a new file for good, for a number of days. `lock` in a `policy/s3-bucket` gives a `mode` and `days` a name, by type of environment, and a bucket asks for it with `lock_policy`. With nothing said there is no lock. In the mode `governance`, someone with every permission can still delete a file early. In `compliance` nobody can.

  It can be added to a bucket in use. Files that are there already get no lock. S3 can never undo a lock for a bucket: only the days for later files can change. The plan in the pull request warns of that, and of a lock that goes or gets weaker.
