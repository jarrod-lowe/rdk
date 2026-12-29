terraform {
  required_providers {
    aws = {
      source = "hashicorp/aws"
    }
  }
}

# All that the other project publishes here, in one lookup. To ask for one name instead would
# stop the plan when it is not there.
data "aws_ssm_parameters_by_path" "published" {
  path            = trimsuffix(var.path, "/")
  recursive       = true
  with_decryption = false
}

locals {
  found = data.aws_ssm_parameters_by_path.published
  types = zipmap(local.found.names, local.found.types)

  # The provider hides all values, as some parameters are secret. These are only addresses, and
  # a plan has to show them. The encrypted text of one that is not plain is refused below.
  text = zipmap(local.found.names, nonsensitive(local.found.values))

  # In the order of var.names.
  wanted     = [for key in sort(keys(var.names)) : var.names[key]]
  missing    = [for name in local.wanted : name if !contains(local.found.names, name)]
  not_plain  = [for name in local.wanted : "${name} (${local.types[name]})" if contains(local.found.names, name) && lookup(local.types, name, "") != "String"]
  too_long   = [for name in local.wanted : "${name} (${length(local.text[name])})" if length(lookup(local.text, name, "")) > 512 && lookup(local.types, name, "") == "String"]
  start_line = "\n  "
}

# A check only warns: the two projects may be deployed in any order.
check "published" {
  assert {
    condition = length(local.missing) == 0
    # Terraform breaks long lines, but not those that begin with a space.
    error_message = "The project ${var.project} does not publish these here yet:${local.start_line}${join(local.start_line, local.missing)}\nThey are empty until it does, and this is deployed after that. If it does publish them, compare the names."
  }
}
