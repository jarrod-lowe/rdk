- **Every table now has backups, for the last 35 days, and an administrator has to run `bootstrap.sh` again in every account**, whether or not you have a table. Until then every apply stops before it changes anything, and a plan warns. The new roles can turn a table's backups on and off, and cannot make, read or restore a copy of one.

  The next deployment turns this on for each `dynamodb-table` that is deployed, in every environment. No table is replaced, and no row changes. The history begins at that moment. AWS charges for it by the size of the table: US$0.228 a month for each GB in Sydney, on top of US$0.285 for storing it. The number of days does not change the price.

  A policy can say another number of days, or turn backups off, by type of environment. This turns them off everywhere: a `kind: policy/dynamodb-table` with `backup: { no-backups: { days: { default: none } } }` and `defaults: { backup: { default: no-backups } }`. A table can also name an entry itself, with `backup_policy`. To pay nothing at all, merge that together with the upgrade.

  Fewer days, or none, drops the older history at once, so the plan in a pull request now warns of that, also for tables in Terraform of your own. The README says how an administrator gets rows back, or puts a whole table back under its own name. If a table is deleted while it has backups, AWS keeps its last state for 35 days, even if the policy says fewer.

  If Terraform of your own sets `point_in_time_recovery` on its tables, it no longer needs `permissions` for that.
