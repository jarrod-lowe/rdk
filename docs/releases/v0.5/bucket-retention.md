- **A bucket keeps old versions for 30 days, and refuses plain HTTP.** It also moves files of 128 KB or more to Intelligent-Tiering on the first day, and removes uploads that were not finished in 7 days. An upgrade adds this to each bucket that is deployed. No bucket is replaced, and no current file is removed. The plan warns that old versions will no longer stay for ever. A bucket with old versions left in it cannot be deleted, even if it looks empty.

  A definition can have `versions: false`, `retention_policy`, `storage_policy`, and `folders` with a shorter retention. A new kind of file, `kind: policy/s3-bucket`, says what each name means in each type of environment. The plan in a pull request warns when files would be removed sooner, or versions paused. The README has examples.

  If Terraform of your own sets versions, lifecycle rules or a bucket policy on one of rdk's buckets, remove that first, as the two would undo each other.
