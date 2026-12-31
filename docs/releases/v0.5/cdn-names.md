- **A website can be at a name of your own, such as `app.example.com` or `example.com`.** A `cdn` connects to a `dns-zone` with the name that it wants, as a user pool does. rdk makes the certificate, and the records for IPv4 and IPv6. The `cloudfront.net` address stays, and redirects to the name with the same path and query. The CDN's `url` is then the name. An administrator runs `bootstrap.sh` before the first deployment with a new name, as for a login page.

  A login page right inside the site's name, such as `login.example.com` for a site at `example.com`, now starts in the same deployment, if both use the same `dns-zone`. Before, somebody had to add an address for `example.com` first.

  If you add a name to a site that people use, first allow the new address in the APIs, buckets and login clients that allow the old one. The plan warns of a gap of about 5 minutes. The pipeline stops a plan that changes or removes the name of a CDN that has deletion protection. That covers a CloudFront distribution in Terraform of your own too. A deployment that takes the name off a CDN which stays will probably fail at its end, as AWS holds on to the certificate for up to about an hour: the site is fine, and running the job again later deletes it.

  The next deployment changes the small function of every CDN once, in place. Nothing else that is deployed changes until you use a name.
