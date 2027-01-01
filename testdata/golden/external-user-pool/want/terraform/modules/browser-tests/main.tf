# The tests open the site as anyone does, which needs nothing in AWS. This passes on where it is.
#
# Tests that log in need a token of a test login, and getting one takes permissions in the user pool.
# So they have a role, and it is made as that of deploy-tests is: this is their module.
module "role" {
  source = "./role"
  count  = var.role_name == null ? 0 : 1

  role_name          = var.role_name
  role_path          = var.role_path
  role_boundary_name = var.role_boundary_name
  environment        = var.environment
  repository         = var.repository
  policy_statements  = var.policy_statements
  values             = var.values
  classification     = var.classification
}
