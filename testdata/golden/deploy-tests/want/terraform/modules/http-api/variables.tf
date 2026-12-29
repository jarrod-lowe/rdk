variable "name" {
  type        = string
  description = "The API's name, as chosen by the naming policy."
}

variable "log_group_name" {
  type        = string
  description = "Name of the CloudWatch log group for the log of requests, as chosen by the naming policy."
}

variable "description" {
  type        = string
  description = "What this API is for."
}

variable "functions" {
  type        = map(string)
  description = "The ARN of each function that answers calls, by its name in the definitions."
}

variable "routes" {
  type = map(object({
    function      = string
    authorization = string
    pool          = optional(string)
    scope         = optional(string)
  }))
  description = "The calls, by method and path, such as GET /threads/{id}: the function that answers each, and how AWS checks who makes it. That is AWS_IAM, or JWT with one of the pools and the scope as a token has it."
}

variable "document_function" {
  type        = string
  nullable    = false
  description = "Which of the functions answers GET /openapi.json, with the document that the API publishes. Anyone can call that, and nothing else."
}

variable "pools" {
  type = map(object({
    issuer     = string
    client_ids = map(string)
  }))
  default     = {}
  nullable    = false
  description = "The user pools whose login tokens calls take, by their names in the definitions: who the tokens are from, and the ID of each client that they can be for."
}

variable "requests_per_second" {
  type        = number
  default     = 50
  nullable    = false
  description = "How many requests a second the API takes, over time."
}

variable "burst" {
  type        = number
  default     = 100
  nullable    = false
  description = "How many requests the API takes at one moment, above requests_per_second."
}

variable "log_retention_days" {
  type        = number
  default     = 30
  nullable    = false
  description = "How many days the log of requests is kept."
}
