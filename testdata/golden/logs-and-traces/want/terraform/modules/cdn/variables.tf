variable "function_name" {
  type        = string
  description = "Name of the CloudFront function that says what a path means."
}

variable "access_name" {
  type        = string
  description = "Name of the origin access control, with which the CDN signs what it asks of the bucket."
}

variable "firewall_name" {
  type        = string
  description = "Start of the firewall's name (AWS WAF), of up to 101 characters. There is one only on the Free plan."
}

variable "description" {
  type        = string
  description = "What this CDN is for."
}

variable "bucket_domain_name" {
  type        = string
  description = "The bucket's own domain name, in its Region."
}

variable "unknown_paths" {
  type        = string
  description = "What a path that is not a file gets: not-found or start-page."
}

variable "plan" {
  type        = string
  default     = "free"
  description = "How the CDN is paid for: free or pay-as-you-go."
}

variable "requests_per_address" {
  type        = number
  default     = 2000
  description = "The most requests that one address may make in 5 minutes. On the Free plan only."
}

variable "deletion_protection" {
  type        = bool
  default     = true
  description = "Whether a deployment that would delete the CDN is refused."
}

variable "errors_alarm_name" {
  type        = string
  description = "Name of the alarm for answers in the 500s, as chosen by the naming policy."
}

variable "alarm" {
  type = object({
    errors = optional(number, 5)
    send   = optional(bool, true)
  })
  default     = {}
  nullable    = false
  description = "From how many answers in the 500s within 5 minutes there is an alarm, and whether it sends messages."
}

variable "alarm_topic" {
  type        = string
  description = "ARN of the SNS topic that gets a message when an alarm goes off, and when it is over. Empty if there is none, and then an alarm tells nobody."
}

variable "helper_function" {
  type        = string
  description = "Name of rdk's function that reads the numbers of CDNs, which the project has once."
}

variable "domain_name" {
  type        = string
  default     = ""
  description = "The full domain name of the site, or empty to use only CloudFront's own address. With one, CloudFront's address redirects to it."
}

variable "domain_proved" {
  type        = string
  default     = ""
  description = "The name of the record that proves the certificate for domain_name, from the module that makes it, so that the certificate is only waited for once the record is there."
}

variable "domain_reached" {
  type        = list(string)
  default     = []
  description = "What the output url waits for: the address records of the sites in the same zone. Its value is not used."
}
