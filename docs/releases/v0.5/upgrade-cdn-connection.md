- **A CDN now connects to its bucket, and you have to edit each `kind: cdn`.** Nothing that is deployed changes. Until the edit, `rdk apply` refuses the definition, and shows the lines to write.

  Move `bucket` under `connections`: `connections: { site-files: [{}] }` replaces `bucket: site-files`. If the CDN has a connection to a `dns-zone`, put the bucket beside it in the same list. There is nothing to set in the new connection, and a CDN has one bucket, as before. The bucket keeps its `served_by`. The `bucket` of a `typescript` app stays as it is too.

  The generated README now lists the connection of each CDN, at both ends.
