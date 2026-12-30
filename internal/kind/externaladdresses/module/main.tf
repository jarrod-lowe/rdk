# lookup.tf reads the parameters.

# A check only warns: the two projects may be deployed in any order.
check "published" {
  assert {
    condition = length(local.missing) == 0
    # Terraform breaks long lines, but not those that begin with a space.
    error_message = "The project ${var.project} does not publish these here yet:${local.start_line}${join(local.start_line, local.missing)}\nThey are empty until it does, and this is deployed after that. If it does publish them, compare the names."
  }
}
