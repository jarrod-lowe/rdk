# The provider here is the zone's own (see providers.tf.json), as the zone can be in another
# account. So every record is here, and nothing else is: what uses a name makes the certificate.
terraform {
  required_providers {
    aws = {
      source = "hashicorp/aws"
    }
  }
}

locals {
  # Where there is no domain there is no full name, and nothing below is made.
  names = var.zone.type == "none" ? {} : { for name in var.asked : name => var.zone.names[name] }
  sites = { for name, full in local.names : name => full if contains(keys(var.site_addresses), name) }
}

# Neither kind of record is ever taken over: Route 53 refuses to create one that is there, even with
# the right value, and the pipeline looks before that.

# AWS renews a certificate only while this record is there.
resource "aws_route53_record" "proof" {
  for_each = local.names

  zone_id         = var.zone.zone_id
  name            = trimsuffix(var.proofs[each.key].name, ".")
  type            = var.proofs[each.key].type
  ttl             = 300
  records         = [var.proofs[each.key].value]
  allow_overwrite = false
}

resource "aws_route53_record" "address" {
  for_each = { for name, full in local.names : name => full if contains(keys(var.addresses), name) }

  zone_id         = var.zone.zone_id
  name            = each.value
  type            = "A"
  allow_overwrite = false

  alias {
    name                   = var.addresses[each.key].target
    zone_id                = var.addresses[each.key].zone_id
    evaluate_target_health = false
  }
}

# The second address of those that also answer over IPv6. It is made once they do, as it waits for var.addresses.
resource "aws_route53_record" "address_ipv6" {
  for_each = { for name, full in local.names : name => full if contains(var.ipv6_names, name) }

  zone_id         = var.zone.zone_id
  name            = each.value
  type            = "AAAA"
  allow_overwrite = false

  alias {
    name                   = var.addresses[each.key].target
    zone_id                = var.addresses[each.key].zone_id
    evaluate_target_health = false
  }
}

# The addresses of sites, for IPv4 and for IPv6. They are apart from the others because a login name waits
# for the first of the two (output sites), and its own address comes after that: in one resource they would be a cycle.
resource "aws_route53_record" "site" {
  for_each = local.sites

  zone_id         = var.zone.zone_id
  name            = each.value
  type            = "A"
  allow_overwrite = false

  alias {
    name                   = var.site_addresses[each.key].target
    zone_id                = var.site_addresses[each.key].zone_id
    evaluate_target_health = false
  }
}

resource "aws_route53_record" "site_ipv6" {
  for_each = local.sites

  zone_id         = var.zone.zone_id
  name            = each.value
  type            = "AAAA"
  allow_overwrite = false

  alias {
    name                   = var.site_addresses[each.key].target
    zone_id                = var.site_addresses[each.key].zone_id
    evaluate_target_health = false
  }
}
