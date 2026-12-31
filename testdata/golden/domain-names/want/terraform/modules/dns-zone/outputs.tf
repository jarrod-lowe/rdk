output "names" {
  value       = { for name in var.asked : name => lookup(local.names, name, "") }
  description = "The full name of each name that is asked for, or an empty text where there is no domain."
}

output "proved" {
  value       = { for name in var.asked : name => contains(keys(local.names), name) ? aws_route53_record.proof[name].fqdn : "" }
  description = "By the name asked for, the name of the record that proves its certificate, once that record is there."
}

# Terraform's provider ends a record's creation only once Route 53 has put it on all its servers.
output "sites" {
  value       = values(local.sites)
  description = "The full names of the sites, once each has its A record."
  depends_on  = [aws_route53_record.site]
}
