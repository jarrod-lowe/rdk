variable "project" {
  type        = string
  description = "The other project's name, for messages."
}

variable "address" {
  type        = string
  description = "The name that the other project publishes the pool under."
}

variable "test_logins" {
  type        = list(string)
  description = "The names of the pool's test logins that tests here use."
}

variable "path" {
  type        = string
  description = "The path in SSM Parameter Store of all that the other project publishes in this environment. It ends with a slash."
}

variable "names" {
  type        = map(string)
  description = "The parameters that say how to log in with each test login, whole, by address and value."
}
