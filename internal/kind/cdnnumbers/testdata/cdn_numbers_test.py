"""Tests cdn_numbers.py as it is in the zip, with a CloudWatch that is not there. Go runs this."""

import sys
import types
import unittest
from datetime import datetime, timezone

sys.path.insert(0, sys.argv.pop(1))

settings = {}


class CloudWatch:
    """Has a number for each minute, by metric, and remembers what it is asked."""

    def __init__(self):
        self.numbers, self.asked, self.error = {}, [], None

    def get_metric_statistics(self, **request):
        self.asked.append(request)
        if self.error:
            raise self.error
        start, end = request["StartTime"].timestamp(), request["EndTime"].timestamp()
        if (end - start) / request["Period"] > 1440:
            raise RuntimeError("AWS gives at most 1,440 points")
        found = self.numbers.get(request["MetricName"], {})
        points = [
            {"Timestamp": datetime.fromtimestamp(t, timezone.utc), request["Statistics"][0]: v, "Unit": "None"}
            for t, v in found.items()
            if start <= t < end
        ]
        return {"Label": request["MetricName"], "Datapoints": points[::-1]}  # in no order that AWS promises


fake = CloudWatch()


def client(name, **options):
    settings.update(options, name=name)
    return fake


sys.modules["boto3"] = types.SimpleNamespace(client=client)
sys.modules["botocore"] = types.ModuleType("botocore")
sys.modules["botocore.config"] = types.SimpleNamespace(Config=dict)

import cdn_numbers  # noqa: E402

CDN = "E1ABCDEFGH2IJK"
NOON = 1798718400  # a whole hour


def at(minute):
    return NOON + 60 * minute


def ask(start, end, period=60, arguments=(CDN,)):
    request = {"StartTime": start, "EndTime": end, "Period": period, "Arguments": list(arguments)}
    result = cdn_numbers.handler({"EventType": "GetMetricData", "GetMetricDataRequest": request}, None)
    [series] = result["MetricDataResults"]
    assert series["StatusCode"] == "Complete" and len(series["Timestamps"]) == len(series["Values"])
    return dict(zip(series["Timestamps"], series["Values"]))


class Numbers(unittest.TestCase):
    def setUp(self):
        fake.__init__()

    def failing(self, minutes):
        """minutes has the requests and the failures of each."""
        fake.numbers = {
            "Requests": {at(m): float(r) for m, (r, _) in minutes.items()},
            "5xxErrorRate": {at(m): 100 * f / r for m, (r, f) in minutes.items()},
        }

    def test_it_asks_for_the_numbers_of_the_cdn_where_they_are(self):
        self.failing({0: (10, 1)})
        ask(at(0), at(2))
        self.assertEqual((settings["name"], settings["region_name"]), ("cloudwatch", "us-east-1"))
        self.assertEqual([r["MetricName"] + " " + r["Statistics"][0] for r in fake.asked], ["5xxErrorRate Average", "Requests Sum"])
        for r in fake.asked:
            self.assertEqual((r["Namespace"], r["Period"]), ("AWS/CloudFront", 60))
            self.assertEqual({d["Name"]: d["Value"] for d in r["Dimensions"]}, {"DistributionId": CDN, "Region": "Global"})
            self.assertEqual((r["StartTime"].timestamp(), r["EndTime"].timestamp()), (at(-13), at(2)))

    def test_one_slow_answer_leaves_time_to_ask_again(self):
        config = settings["config"]
        self.assertEqual(config["retries"], {"mode": "standard", "total_max_attempts": 2})
        self.assertLess(config["read_timeout"] * 2, 4)

    def test_no_visits_are_no_errors(self):
        self.assertEqual(ask(at(0), at(3)), {at(0): 0, at(1): 0, at(2): 0})
        self.assertEqual(len(fake.asked), 1)

    def test_without_errors_it_asks_once(self):
        self.failing({m: (50, 0) for m in range(-13, 3)})
        self.assertEqual(set(ask(at(0), at(3)).values()), {0})
        self.assertEqual(len(fake.asked), 1)

    def test_a_rate_is_a_count_again(self):
        for requests, failed in ((3, 1), (7, 5), (1, 1), (100000, 4), (333333, 100)):
            self.failing({0: (requests, failed)})
            self.assertEqual(ask(at(0), at(1)), {at(0): failed})

    def test_five_minutes_count_together_and_no_more(self):
        self.failing({m: (10, 1) for m in range(-13, 1)})
        self.assertEqual(ask(at(0), at(1)), {at(0): 5})
        self.failing({-4: (10, 2), 0: (10, 3)})
        self.assertEqual(ask(at(0), at(1)), {at(0): 5})
        self.failing({-5: (10, 2), 0: (10, 3)})
        self.assertEqual(ask(at(0), at(1)), {at(0): 3})

    def test_what_comes_late_still_counts(self):
        self.failing({0: (10, 7)})
        got = ask(at(-2), at(16))
        self.assertEqual({m: got[at(m)] for m in range(-2, 16)}, {m: 7 if 0 <= m <= 13 else 0 for m in range(-2, 16)})

    def test_a_rate_that_comes_before_its_requests_waits_for_them(self):
        fake.numbers = {"5xxErrorRate": {at(0): 50.0}}
        self.assertEqual(ask(at(0), at(1)), {at(0): 0})

    def test_every_minute_from_the_start_and_not_the_end(self):
        self.assertEqual(list(ask(at(0) + 20, at(3))), [at(0), at(1), at(2)])
        self.assertEqual(list(ask(at(0), at(2) + 1)), [at(0), at(1), at(2)])
        self.assertEqual(ask(at(0), at(0)), {})

    def test_a_graph_with_a_longer_period_has_its_worst_minute(self):
        self.failing({4: (10, 6)})
        self.assertEqual(ask(at(0), at(30), 300), {at(0): 6, at(5): 6, at(10): 6, at(15): 6, at(20): 0, at(25): 0})
        self.failing({18: (10, 6)})
        self.assertEqual(ask(at(0), at(20), 300), {at(0): 0, at(5): 0, at(10): 0, at(15): 6})

    def test_a_graph_of_a_day_or_more_is_asked_for_in_parts(self):
        self.failing({m: (10, 1) for m in range(-13, 3 * 1440)})
        got = ask(at(0), at(3 * 1440), 300)
        self.assertEqual((len(got), set(got.values())), (3 * 288, {5}))
        rates = [r for r in fake.asked if r["MetricName"] == "5xxErrorRate"]
        self.assertEqual(rates[0]["StartTime"].timestamp(), at(-13))
        self.assertEqual([r["EndTime"] for r in rates[:-1]], [r["StartTime"] for r in rates[1:]])
        self.assertEqual(rates[-1]["EndTime"].timestamp(), at(3 * 1440))

    def test_what_is_wrong_is_never_a_zero(self):
        for bad in (["x"], [], [CDN, CDN], [7], [CDN + "\n"], ["e1abcdefgh2ijk"], ["*"], [""]):
            with self.assertRaises(ValueError) as caught:
                ask(at(0), at(1), arguments=bad)
            self.assertEqual(str(caught.exception), "the argument is not the id of a CDN")
        for period in (0, 30, 90):
            with self.assertRaises(ValueError):
                ask(at(0), at(1), period)
        self.assertEqual(fake.asked, [])
        for event in ({}, {"EventType": "Other"}, {"EventType": "GetMetricData"}):
            with self.assertRaises((KeyError, ValueError)):
                cdn_numbers.handler(event, None)
        fake.error = RuntimeError("AccessDenied")
        with self.assertRaises(RuntimeError):
            ask(at(0), at(1))

    def test_an_answer_that_cannot_be_read_is_an_error(self):
        for bad in (float("nan"), float("inf"), -1.0):
            fake.numbers = {"5xxErrorRate": {at(0): bad}}
            with self.assertRaises(ValueError):
                ask(at(0), at(1))
        real = fake.get_metric_statistics
        for answer in ({}, {"Datapoints": [{"Timestamp": datetime.now(timezone.utc)}]}, {"Datapoints": [{"Average": 1.0}]}):
            fake.get_metric_statistics = lambda answer=answer, **_: answer
            with self.assertRaises(KeyError):
                ask(at(0), at(1))
        fake.get_metric_statistics = real

    def test_it_says_what_it_is(self):
        self.assertIn("500s", cdn_numbers.handler({"EventType": "DescribeGetMetricData"}, None)["Description"])


unittest.main()
