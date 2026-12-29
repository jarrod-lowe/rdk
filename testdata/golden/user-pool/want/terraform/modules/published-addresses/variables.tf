variable "parameters" {
  type = map(object({
    name  = string
    value = string
  }))
  description = "What to publish, by address and value: the parameter's whole name, and the text to put in it."
}
