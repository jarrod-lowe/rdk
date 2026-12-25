package lambda

import (
	"reflect"
	"regexp"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

var everyCapability = []offer.Capability{offer.Principal, offer.KeyValue, offer.Service}

func invoke(service, source string, first bool) map[string]any {
	return map[string]any{"profile": "invoke", "service": service, "source": source, "permission_first": first}
}

func TestInvokeEffects(t *testing.T) {
	for name, tc := range map[string]struct {
		settings map[string]any
		want     offer.ServicePermission
	}{
		"a rule": {invoke("events.amazonaws.com", "rule_arn", true),
			offer.ServicePermission{Service: "events.amazonaws.com", Source: offer.RefTo("rule_arn", ""), First: true}},
		"an API, with an ending": {invoke("apigateway.amazonaws.com", "execution_arn/*/*", true),
			offer.ServicePermission{Service: "apigateway.amazonaws.com", Source: offer.RefTo("execution_arn", "/*/*"), First: true}},
		"a log group, with a colon": {invoke("logs.amazonaws.com", "log_group_arn:*", true),
			offer.ServicePermission{Service: "logs.amazonaws.com", Source: offer.RefTo("log_group_arn", ":*"), First: true}},
		"a bucket, whose ARN has no account": {invoke("s3.amazonaws.com", "bucket_arn", true),
			offer.ServicePermission{Service: "s3.amazonaws.com", Source: offer.RefTo("bucket_arn", ""), SourceAccount: true, First: true}},
		"a bucket, by the region's principal": {invoke("s3.ap-southeast-2.amazonaws.com", "bucket_arn", true),
			offer.ServicePermission{Service: "s3.ap-southeast-2.amazonaws.com", Source: offer.RefTo("bucket_arn", ""), SourceAccount: true, First: true}},
		"a bucket, in China": {invoke("s3.amazonaws.com.cn", "bucket_arn", true),
			offer.ServicePermission{Service: "s3.amazonaws.com.cn", Source: offer.RefTo("bucket_arn", ""), SourceAccount: true, First: true}},
		"an alarm, not waiting": {invoke("lambda.alarms.cloudwatch.amazonaws.com", "alarm_arn", false),
			offer.ServicePermission{Service: "lambda.alarms.cloudwatch.amazonaws.com", Source: offer.RefTo("alarm_arn", "")}},
	} {
		t.Run(name, func(t *testing.T) {
			tc.want.Output, tc.want.Action = "function_arn", "lambda:InvokeFunction"
			effects, err := New().Effects("fn", nil, tc.settings, nil, everyCapability)
			if err != nil {
				t.Fatal(err)
			}
			var pairs []string
			permissions := 0
			for _, e := range effects {
				if err := e.Valid(); err != nil {
					t.Error(err)
				}
				if p, ok := e.Permission(); ok {
					permissions++
					if !reflect.DeepEqual(p, tc.want) {
						t.Errorf("permission = %+v, want %+v", p, tc.want)
					}
				}
				if p, ok := e.Pair(); ok {
					pairs = append(pairs, p.Key)
				}
			}
			if permissions != 1 || !reflect.DeepEqual(pairs, []string{"function_arn", "function_name"}) {
				t.Errorf("%d permissions, pairs %v", permissions, pairs)
			}
		})
	}
}

func TestInvokeEffectsRefuseWhatParseShouldHave(t *testing.T) {
	for name, s := range map[string]map[string]any{
		"another profile":     {"profile": "poll", "service": "x", "source": "y", "permission_first": true},
		"no permission_first": {"profile": "invoke", "service": "events.amazonaws.com", "source": "rule_arn"},
	} {
		if _, err := New().Effects("fn", nil, s, nil, everyCapability); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// The settings' text goes into a Terraform expression and an IAM condition, so
// the patterns are what keeps an expression or a wildcard principal out.
func TestInvokeSettingPatterns(t *testing.T) {
	patterns := map[string]*regexp.Regexp{}
	for _, f := range New().Offer().Settings {
		if f.Pattern != "" {
			patterns[f.Name] = regexp.MustCompile(f.Pattern)
		}
	}
	for field, cases := range map[string]map[string]bool{
		"service": {"events.amazonaws.com": true, "s3.amazonaws.com": true, "lambda.alarms.cloudwatch.amazonaws.com": true, "ec2.amazonaws.com.cn": true,
			"*": false, "": false, "amazonaws.com": false, "events.amazonaws.com\n": false, "events.amazonaws.com.evil.example": false,
			"123456789012": false, "arn:aws:iam::123456789012:root": false, "${var.x}.amazonaws.com": false},
		"source": {"rule_arn": true, "execution_arn/*/*": true, "execution_arn/$default/*": true, "log_group_arn:*": true, "a/-/b.c": true,
			"*": false, "": false, "Rule": false, "rule-arn": false, "rule_arn*": false, "a/${b}": false, "a/%{b}": false,
			"a/\"b": false, "a/b\n": false, "a\n/b": false, "a b": false, "module.x": false},
	} {
		for text, want := range cases {
			if got := patterns[field].MatchString(text); got != want {
				t.Errorf("%s %q: match = %v, want %v", field, text, got, want)
			}
		}
	}
}

func TestOfferHasOnlyInvoke(t *testing.T) {
	o := New().Offer()
	if err := o.Validate(); err != nil {
		t.Error(err)
	}
	if !reflect.DeepEqual(o.Requires, []offer.Capability{offer.Service}) {
		t.Errorf("Requires = %v", o.Requires)
	}
	var names []string
	for _, f := range o.Settings {
		names = append(names, f.Name)
		if f.Name == "profile" && !reflect.DeepEqual(f.Choices, []string{"invoke"}) {
			t.Errorf("profiles = %v", f.Choices)
		}
		if f.Name == "permission_first" && (f.Type != schema.BoolType || f.Default != true) {
			t.Errorf("permission_first = %+v", f)
		}
	}
	if want := []string{"profile", "service", "source", "permission_first", "access"}; !reflect.DeepEqual(names, want) {
		t.Errorf("settings = %v, want %v", names, want)
	}
}

func TestDeliveredKeyIsAnEnvironmentVariable(t *testing.T) {
	if got := New().DeliveredKey("photo-store", "bucket_name"); got != "PHOTO_STORE_BUCKET_NAME" {
		t.Errorf("got %q", got)
	}
}
