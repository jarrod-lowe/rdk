- **rdk can make DynamoDB tables, and an administrator has to run `bootstrap.sh` again in every account**, whether or not you use this. Until then every apply stops before it changes anything, and a plan warns. The new roles can make a table and use its rows. Nothing else that is deployed changes.

  A new kind of file, `kind: dynamodb-table`, makes a table with text keys, and an attribute that says when a row expires. AWS charges for what is used, in every environment, up to a ceiling. AWS refuses to delete the table until its definition says `deletion_protection: false`. Another new kind, `policy/dynamodb-table`, can change the ceilings, or make a table provisioned. AWS charges for that all the time, so `rdk apply` warns.

  A function that connects to a table can read and write rows, or only read them, and `rows` holds it to some partition keys. No function can scan a table. The README has examples.

  rdk's part of the permissions boundary is 462 characters longer. A repository whose modules ask for a lot in `access` may now have too much: `rdk apply` then says so, and by how much.
