- **rdk can serve a bucket's files as a website, and an administrator has to run `bootstrap.sh` again in every account**, whether or not you use this. Until then every apply stops before it changes anything, and a plan warns. The new roles can make CloudFront distributions, with their functions and firewalls, and put them on CloudFront's Free plan. They can never choose a paid plan. Nothing that is deployed changes.

  A new kind of file, `kind: cdn`, names a bucket, and the bucket names the CDN back with the new field `served_by`. Everyone can then read all the files in that bucket, over HTTPS, from an address that ends in `cloudfront.net`. The bucket itself stays closed. A path that is no file is a 404, or your start page with `unknown_paths: start-page`. There is no domain name of your own yet.

  It is on CloudFront's Free plan, where a flood of visitors costs nothing at CloudFront. AWS allows three of those in an account. If it refuses one, the deployment fails and a new site stays closed, but its CDN and firewall exist and are charged by use until you change the plan or delete them. Another new kind, `policy/cdn`, can choose `pay-as-you-go` by type of environment, which has no hard limit.

  A deployment cannot delete a CDN until you have deployed `deletion_protection: false`. The pipeline now stops before it changes anything if a plan would delete one, also one in Terraform of your own, which needs the tag `rdk:deletable` with the value `true`. `kind: published-addresses` can publish a CDN's `url`.

  The apply role has one more managed policy, whose name ends in `-rdk-web`. The roles now also let a module of your own make distributions with the project's tags, without `permissions`.
