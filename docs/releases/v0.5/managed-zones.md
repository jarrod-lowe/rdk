- **rdk can make the Route 53 zone of a domain.** Say `{ type: managed, domain: test.example.com }` for a `dns-zone` in the deployment file, and `bootstrap.sh` asks, makes the zone, and prints the name servers for the NS record that a person adds in the zone above. Environments of one account with the same domain share the zone. It costs US$0.50 a month.

  rdk never takes over a zone that exists, and never deletes one. `bootstrap.sh` lists the zones that it made and that the project no longer uses. It tags a zone with `rdk:project` and `rdk:zone-stack`, and puts these right if somebody changed them.

  **A deployment now stops before it changes anything if it would make a certificate in a zone that the internet doesn't use yet.** That is so for the type `route53` too. Before, it waited half an hour and failed with some parts made. A plan warns.

  Nothing that is deployed changes, and the upgrade needs no new bootstrap.
