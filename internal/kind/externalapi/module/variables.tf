variable "project" {
  type        = string
  description = "The other project's name, for messages."
}

variable "address" {
  type        = string
  description = "The name that the other project publishes the API's address under."
}

variable "path" {
  type        = string
  description = "The path in SSM Parameter Store of all that the other project publishes in this environment. It ends with a slash."
}

variable "names" {
  type        = map(string)
  description = "The parameters that have the API's url and arn, whole, by address and value."
}
