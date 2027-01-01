terraform {
  required_providers {
    aws = {
      source = "hashicorp/aws"
    }
  }
}

data "aws_region" "current" {}

locals {
  # Every graph that there can be, in the order of the page. Each list is a row. The module of a kind
  # has the lines, under the graph's name here. A graph without lines is left out, and so is a row
  # without graphs.
  rows = [
    [
      { graph = "cdn_visits", stat = "Sum", title = "CDN visits" },
      { graph = "cdn_errors", stat = "Average", title = "CDN answers in the 500s", unit = "% of visits" },
      { graph = "cdn_refused", stat = "Average", title = "CDN answers in the 400s", unit = "% of visits" },
    ],
    [
      { graph = "api_calls", stat = "Sum", title = "API calls" },
      { graph = "api_errors", stat = "Sum", title = "API answers in the 500s" },
      { graph = "api_time", stat = "p95", title = "API time to answer (95% are faster)" },
    ],
    [
      { graph = "function_runs", stat = "Sum", title = "Function runs" },
      { graph = "function_failures", stat = "Sum", title = "Function runs that failed" },
      { graph = "function_refused", stat = "Sum", title = "Function runs refused, too many at once" },
      { graph = "function_time", stat = "p95", title = "Function time (95% are faster)" },
    ],
    [
      { graph = "queue_waiting", stat = "Maximum", title = "Queue messages that wait" },
      { graph = "queue_oldest", stat = "Maximum", title = "Age of a queue's oldest message" },
      { graph = "queue_set_aside", stat = "Maximum", title = "Queue messages that were set aside" },
    ],
    [
      { graph = "schedule_starts", stat = "Sum", title = "Tries to start what is scheduled" },
      { graph = "schedule_failures", stat = "Sum", title = "Tries to start that failed" },
    ],
    [
      { graph = "job_starts", stat = "Sum", title = "Jobs of step functions started" },
      { graph = "job_failures", stat = "Sum", title = "Jobs that failed" },
      { graph = "job_timeouts", stat = "Sum", title = "Jobs that ran out of time" },
      { graph = "job_time", stat = "p95", title = "Job time (95% are faster)" },
    ],
    [
      { graph = "test_runs", stat = "Sum", title = "Runs of scheduled tests" },
      { graph = "test_failures", stat = "Sum", title = "Runs of scheduled tests that failed" },
    ],
    [
      { graph = "table_used", stat = "Sum", title = "Table capacity used by reads and writes" },
      { graph = "table_refused", stat = "Sum", title = "Table reads and writes refused, for lack of capacity" },
    ],
  ]
  graphs = [for g in flatten(local.rows) : g.graph]

  # A count, or a part of one in percent.
  filled = ["Average", "Sum"]

  # AWS's sizes: a page is 24 columns wide, and an alarm widget has at most 100 alarms.
  columns         = 24
  most_alarms     = 100
  heading_height  = 3
  graph_height    = 6
  alarms_in_a_row = 4

  heading = <<-EOT
    # ${var.project}: ${var.environment}

    rdk makes this page from the project's definitions. The next deployment undoes a change that is made here.
  EOT

  alarms      = flatten([for s in values(var.shown) : s.alarms])
  alarm_pages = chunklist(local.alarms, local.most_alarms)
  # A line for the title and some space, and one for every four alarms.
  alarm_heights = [for page in local.alarm_pages : 2 + ceil(length(page) / local.alarms_in_a_row)]
  graphs_start  = local.heading_height + sum(concat([0], local.alarm_heights))

  lines = {
    for graph in local.graphs : graph => flatten([
      for name, s in var.shown : [
        for l in lookup(s.lines, graph, []) : {
          name   = concat([l.namespace, l.metric], flatten([for k, v in l.dimensions : [k, v]]))
          label  = join(" ", compact([name, l.part]))
          region = l.region
        }
      ]
    ])
  }
  shown_rows = [
    for row in [for r in local.rows : [for g in r : g if length(local.lines[g.graph]) > 0]] : row if length(row) > 0
  ]

  # Names and numbers only: nothing here shows a log.
  widgets = concat(
    [{
      type       = "text"
      x          = 0
      y          = 0
      width      = local.columns
      height     = local.heading_height
      properties = { markdown = local.heading }
    }],
    [for i, page in local.alarm_pages : {
      type   = "alarm"
      x      = 0
      y      = local.heading_height + sum(concat([0], slice(local.alarm_heights, 0, i)))
      width  = local.columns
      height = local.alarm_heights[i]
      properties = {
        title  = length(local.alarm_pages) == 1 ? "Alarms" : "Alarms (${i + 1} of ${length(local.alarm_pages)})"
        alarms = page
        # Those that are on come first.
        sortBy = "stateUpdatedTimestamp"
      }
    }],
    flatten([for i, row in local.shown_rows : [for j, g in row : {
      type   = "metric"
      x      = j * local.columns / length(row)
      y      = local.graphs_start + i * local.graph_height
      width  = local.columns / length(row)
      height = local.graph_height
      properties = {
        title  = g.title
        view   = "timeSeries"
        stat   = g.stat
        period = 300
        # AWS wants one for the graph. Each line has its own, as CloudFront's numbers are only in us-east-1.
        region = data.aws_region.current.region
        yAxis = { left = { for k, v in {
          min       = 0
          label     = try(g.unit, null)
          showUnits = can(g.unit) ? false : null
        } : k => v if v != null } }
        # AWS has no number for a time when nothing happened. In a count that is a 0. Without it, one
        # failure on a quiet day would be a dot that nobody sees (measured), and not a line that goes up.
        # So a count is a hidden metric, and an expression that fills it. The same
        # holds for a part in percent: no visits are no errors.
        metrics = concat(
          [for n, l in local.lines[g.graph] : concat(l.name, [{ label = l.label, region = l.region }]) if !contains(local.filled, g.stat)],
          [for n, l in local.lines[g.graph] : concat(l.name, [{ id = "m${n}", visible = false, region = l.region }]) if contains(local.filled, g.stat)],
          [for n, l in local.lines[g.graph] : [{ expression = "FILL(m${n}, 0)", label = l.label, region = l.region }] if contains(local.filled, g.stat)],
        )
      }
    }]]),
  )
}

resource "aws_cloudwatch_dashboard" "this" {
  dashboard_name = var.name
  dashboard_body = jsonencode({
    start   = "-PT24H"
    widgets = local.widgets
  })

  lifecycle {
    precondition {
      condition     = length(setsubtract(flatten([for s in values(var.shown) : keys(s.lines)]), local.graphs)) == 0
      error_message = "There is a line for a graph that the dashboard does not have. This is a fault in rdk, so please report it."
    }
  }
}
