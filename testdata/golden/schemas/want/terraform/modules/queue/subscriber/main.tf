# One subscriber: what takes events from a bus to a queue, or starts a job with each (DD-64, DD-80). AWS makes and deletes only one of a bus at a time, so
# the root module calls this once for each, with the one before it in after.

terraform {
  required_providers {
    aws = {
      source = "hashicorp/aws"
    }
  }
}

# The provider adds its tags to its own resources, and not to what the Cloud Control API makes. The deploy roles can only
# touch a subscriber that has them.
data "aws_default_tags" "this" {}

locals {
  # What AWS does with an event, by what gets it. All that depends on that is here. Both forms read what is beside the
  # event, which the relay or a step function wrote.
  deliveries = {
    # The message is the event as it was sent, as there is no transformer.
    queue = {
      InvokeConfiguration = {
        TargetArn = var.subscription.target
        RoleArn   = var.subscription.role
        SqsParameters = { MessageAttributes = {
          for name in ["change", "event", "id", "time"] : name => { DataType = "String", StringValue = "{% $events.Metadata.${name} %}" }
        } }
      }
    }
    # The job's input is the event, with what is beside it. With the target that AWS has for step functions, the input
    # would always be a list. So this is the call itself, one for each event. $events is a list there, and has one:
    # https://docs.aws.amazon.com/eventbridge/latest/userguide/eb-custom-bus-universal-targets.html
    # AWS takes its fields only with a capital letter first, unlike in the service's own API (seen in AWS).
    step_function = {
      InvokeConfiguration = {
        TargetArn = "arn:${try(split(":", var.subscription.target)[1], "aws")}:events:::aws-sdk:sfn:startExecution"
        RoleArn   = var.subscription.role
        UniversalTargetParameters = { Input = join("", [
          "{% { \"StateMachineArn\": ${jsonencode(var.subscription.target)}, \"Input\": $string({ ",
          join("", [for name in ["event", "change", "id", "time"] : "\"${name}\": $events[0].Metadata.${name}, "]),
          "\"data\": $events[0].Data }) } %}",
        ]) }
      }
      BatchConfiguration = { MaxBatchSize = 1, MaxBatchWindowInSeconds = 0 }
    }
  }
}

# The provider has no resource of its own for this.
resource "aws_cloudcontrolapi_resource" "subscriber" {
  type_name = "AWS::EventsV2::Subscriber"

  desired_state = jsonencode(merge(local.deliveries[var.subscription.sort], {
    Name             = var.subscription.name
    EventBusArn      = var.subscription.bus
    Type             = "UNORDERED"
    StartingPosition = "LATEST"

    # Of what is beside the event, which has its name, and of the event itself.
    FilterConfiguration = { Filters = concat(
      [{ Scope = "METADATA", Pattern = var.subscription.names }],
      var.subscription.data == null ? [] : [{ Scope = "DATA", Pattern = var.subscription.data }],
    ) }

    # So many tries that only the time ends them.
    RetryPolicy            = { MaxEventAgeInSeconds = 60 * var.subscription.keep_trying_minutes, MaxRetryAttempts = 185 }
    OnFailureConfiguration = { Arn = var.subscription.undelivered }

    # Nothing else may be here, such as the classification (DD-78). AWS keeps the list in an order of its own, and a change is
    # sent by the place in the list. So a new value of one tag can go to another, such as the environment, which the
    # deploy role may not change (measured on 2027-01-01). These two never change.
    Tags = [for key, value in data.aws_default_tags.this.tags : { Key = key, Value = value }]
  }))

  lifecycle {
    precondition {
      condition     = length(data.aws_default_tags.this.tags) > 0
      error_message = "The AWS provider has no default tags, so nobody could tell whose subscriber this is. This is an rdk bug: report it."
    }
  }

  # Only for the order.
  depends_on = [var.after]
}
