"""Says how many answers in the 500s a CDN gave, for its alarm.

CloudFront's numbers are only in us-east-1, and an alarm sees its own Region only. So CloudWatch
calls this function, once a minute for each alarm. A CDN's id is the one argument.

CloudFront gives a rate and not a count, and gives each minute some minutes late, while an alarm looks
at the newest minute. So the value of a minute is the highest count of any 5 minutes in a row that
ended in the last 10. What comes late then still counts.

Whatever goes wrong stops the function, and is never a 0. The alarm then says that it has no data.
Nothing is logged but that error.

The .zip beside this file holds the same text. rdk makes both.
"""

import math
import re
from datetime import datetime, timezone

import boto3
from botocore.config import Config

MINUTE = 60
TOGETHER = 5  # the alarm is about this many minutes
LATE = 10  # and looks back over this many ends of them
MOST = 1440  # minutes that AWS gives in one answer

DISTRIBUTION = re.compile(r"E[A-Z0-9]{7,31}")

# An alarm waits for 4.5 seconds, and Lambda stops this after 4. One slow answer leaves time to ask again.
cloudwatch = boto3.client(
    "cloudwatch",
    region_name="us-east-1",
    config=Config(connect_timeout=1, read_timeout=1.5, retries={"mode": "standard", "total_max_attempts": 2}),
)


def handler(event, _context):
    kind = event["EventType"]
    if kind == "DescribeGetMetricData":
        return {"Description": "Answers in the 500s that a CDN gave within 5 minutes. The argument is the CDN's id."}
    if kind != "GetMetricData":
        raise ValueError("this is no request for numbers")

    request = event["GetMetricDataRequest"]
    arguments, period = request["Arguments"], int(request["Period"])
    if len(arguments) != 1 or not isinstance(arguments[0], str) or not DISTRIBUTION.fullmatch(arguments[0]):
        raise ValueError("the argument is not the id of a CDN")
    if period < MINUTE or period % MINUTE:
        raise ValueError("the period is not in whole minutes")

    start = int(request["StartTime"]) // period * period
    times = list(range(start, math.ceil(request["EndTime"]), period))
    failed = failures(arguments[0], start - (TOGETHER + LATE - 2) * MINUTE, start + len(times) * period) if times else {}
    values = [max(highest(failed, minute) for minute in range(t, t + period, MINUTE)) for t in times]
    return {
        "MetricDataResults": [
            {"StatusCode": "Complete", "Label": "Answers in the 500s within 5 minutes", "Timestamps": times, "Values": values}
        ]
    }


def highest(failed, minute):
    """The highest count of 5 minutes in a row, of those that end in the 10 minutes up to this one."""
    ends = [minute - n * MINUTE for n in range(LATE)]
    return max(sum(failed.get(end - n * MINUTE, 0) for n in range(TOGETHER)) for end in ends)


def failures(cdn, start, end):
    """The answers in the 500s in each minute that had some."""
    rates = {minute: rate for minute, rate in numbers(cdn, "5xxErrorRate", "Average", start, end).items() if rate > 0}
    if not rates:
        return {}
    # A minute can have its rate before its requests. It counts once both are there.
    requests = numbers(cdn, "Requests", "Sum", start, end)
    return {minute: round(rate / 100 * requests.get(minute, 0)) for minute, rate in rates.items()}


def numbers(cdn, metric, statistic, start, end):
    """One number for each minute that has one. AWS has none for a minute without visits."""
    found = {}
    # An alarm asks about some minutes. The graph of one can be of days, which takes more than one call.
    for first in range(start, end, MOST * MINUTE):
        # Not GetMetricData, which has no free calls.
        answer = cloudwatch.get_metric_statistics(
            Namespace="AWS/CloudFront",
            MetricName=metric,
            Dimensions=[{"Name": "DistributionId", "Value": cdn}, {"Name": "Region", "Value": "Global"}],
            StartTime=datetime.fromtimestamp(first, timezone.utc),
            EndTime=datetime.fromtimestamp(min(first + MOST * MINUTE, end), timezone.utc),
            Period=MINUTE,
            Statistics=[statistic],
        )
        found.update({int(point["Timestamp"].timestamp()): float(point[statistic]) for point in answer["Datapoints"]})
    if not all(math.isfinite(number) and number >= 0 for number in found.values()):
        raise ValueError("AWS gave something that is no count")
    return found
