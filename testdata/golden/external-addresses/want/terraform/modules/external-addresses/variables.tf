variable "project" {
  type        = string
  description = "The other project's name, for messages."
}

variable "path" {
  type        = string
  description = "The path in SSM Parameter Store of all that the other project publishes in this environment. It ends with a slash."
}

variable "names" {
  type        = map(string)
  description = "The parameter that has each value wanted, whole, by address and value."
}
