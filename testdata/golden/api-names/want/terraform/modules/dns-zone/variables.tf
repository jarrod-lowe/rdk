variable "zone" {
  type = object({
    type    = string
    zone_id = string
    names   = map(string)
  })
  description = "What the zone is in this environment: route53, managed, by-role or none, its ID in Route 53, and the full name of each name that is asked for."
}

variable "asked" {
  type        = list(string)
  description = "The names that are asked for, the same in every environment."
}

variable "proofs" {
  type = map(object({
    name  = string
    type  = string
    value = string
  }))
  description = "By the name asked for, the record that proves its certificate, or null where there is no domain."
}

# Apart from the proofs, as an address is known only once the certificate is proved.
variable "addresses" {
  type = map(object({
    target  = string
    zone_id = string
  }))
  description = "By the name asked for, the host name of AWS's that it leads to, and that host's own zone, or null where there is no domain."
}

variable "ipv6_names" {
  type        = list(string)
  default     = []
  description = "The names in addresses that get a record for IPv6 too, the same in every environment."
}

variable "site_addresses" {
  type = map(object({
    target  = string
    zone_id = string
  }))
  default     = {}
  description = "The same as addresses, for the names that are sites. Each gets a record for IPv6 too."
}
