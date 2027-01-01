variable "name" {
  type        = string
  description = "Dashboard name, whole. An account has one of a name, whatever the Region. Changing it replaces the dashboard."
}

variable "project" {
  type        = string
  description = "The project's name, for the page's heading."
}

variable "environment" {
  type        = string
  description = "The environment's name, for the page's heading."
}

variable "shown" {
  type = map(object({
    alarms = optional(list(string), [])
    lines = optional(map(list(object({
      namespace  = string
      metric     = string
      dimensions = map(string)
      region     = string
      part       = optional(string)
    }))), {})
  }))
  description = "What belongs on the page, by the name of the definition that it is about: the ARNs of its alarms, and its lines for each graph. A line is called after the definition, and its part if it has one."
}
