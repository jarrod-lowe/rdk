package pipeline

import (
	"strings"
	"testing"
)

// AWS drops the history of a table at once, and "(update)" does not say so. It can come from
// an edit far from the table, in a policy.
func TestPlanSummaryWarnsWhenBackupsAreLost(t *testing.T) {
	t.Parallel()
	const (
		warning = "**Warning:** this turns off the backups of a table or keeps them for fewer days, or may do so: "
		after   = ". AWS then drops the older history at once, and nobody can get it back. The rows that are in the table now stay.\n"
		table   = "`module.main.aws_dynamodb_table.this`"
		unknown = " (35 days now, and the plan does not know the new number)"
	)
	backups := func(recovery string) string {
		return `{"name": "hunter2", "point_in_time_recovery": [` + recovery + `]}`
	}
	const days35, days7, days1, off = `{"enabled": true, "recovery_period_in_days": 35}`, `{"enabled": true, "recovery_period_in_days": 7}`,
		`{"enabled": true, "recovery_period_in_days": 1}`, `{"enabled": false, "recovery_period_in_days": 0}`
	update := func(before, after, more string) string {
		return `"actions": ["update"], "before": ` + backups(before) + `, "after": ` + backups(after) + more
	}
	for name, c := range map[string]struct {
		change string
		want   string // after the address, or "no" for no warning
	}{
		"off":                         {update(days35, off, ""), " (from 35 days to none)"},
		"off, and it keeps a number":  {update(days35, `{"enabled": false, "recovery_period_in_days": 35}`, ""), " (from 35 days to none)"},
		"the block is gone":           {update(days7, "", ""), " (from 7 days to none)"},
		"fewer days":                  {update(days35, days7, ""), " (from 35 days to 7 days)"},
		"one day":                     {update(days7, days1, ""), " (from 7 days to 1 day)"},
		"from AWS's own number":       {update(`{"enabled": true, "recovery_period_in_days": null}`, days7, ""), " (from 35 days to 7 days)"},
		"the days are not known":      {update(days35, `{"enabled": true}`, `, "after_unknown": {"point_in_time_recovery": [{"recovery_period_in_days": true}]}`), unknown},
		"on or off is not known":      {update(days35, `{"recovery_period_in_days": 35}`, `, "after_unknown": {"point_in_time_recovery": [{"enabled": true}]}`), unknown},
		"nothing is known":            {`"actions": ["update"], "before": ` + backups(days35) + `, "after": {}, "after_unknown": {"point_in_time_recovery": true}`, unknown},
		"off, the days are not known": {update(days35, `{"enabled": false}`, `, "after_unknown": {"point_in_time_recovery": [{"recovery_period_in_days": true}]}`), " (from 35 days to none)"},
		"sensitive":                   {update(days35, days7, `, "after_sensitive": {"point_in_time_recovery": [{"recovery_period_in_days": true}]}`), ""},
		"sensitive as a whole":        {update(days35, days7, `, "before_sensitive": {"point_in_time_recovery": true}`), ""},
		"another is not known":        {update(days35, days35, `, "after_unknown": {"arn": true, "point_in_time_recovery": [{}]}`), "no"},
		"on":                          {update(off, days7, ""), "no"},
		"on, the days are not known":  {update(off, `{"enabled": true}`, `, "after_unknown": {"point_in_time_recovery": [{"recovery_period_in_days": true}]}`), "no"},
		"on, where nothing was said":  {update("", days35, ""), "no"},
		"more days":                   {update(days7, days35, ""), "no"},
		"another change":              {update(days7, days7, ""), "no"},
		"never any":                   {update(off, off, ""), "no"},
		"no change":                   {`"actions": ["no-op"], "before": ` + backups(days7) + `, "after": ` + backups(days7), "no"},
		"new":                         {`"actions": ["create"], "before": null, "after": ` + backups(off), "no"},
		"deleted":                     {`"actions": ["delete"], "before": ` + backups(days35) + `, "after": null`, "no"},
		"replaced":                    {`"actions": ["delete", "create"], "before": ` + backups(days35) + `, "after": ` + backups(off), "no"},
		"forgotten":                   {`"actions": ["forget"], "before": ` + backups(days35) + `, "after": null`, "no"},
	} {
		for _, address := range []string{table, "`module.news.aws_dynamodb_table.rows`"} { // rdk's, and a custom one
			t.Run(name+" "+address, func(t *testing.T) {
				s := newSandbox(t, sample())
				s.write("rdk-managed/terraform/main.tf.json", `{"module": {"news": {"source": "../../terraform/news"}}}`)
				code, out := s.run("plan-summary.sh", "dev", "false", s.write("p.json",
					`{"resource_changes": [{"address": "`+strings.Trim(address, "`")+`", "type": "aws_dynamodb_table", "change": {`+c.change+`}}]}`))
				if code != 0 {
					t.Fatalf("exit %d:\n%s", code, out)
				}
				if c.want == "no" {
					mustNotContain(t, "summary", out, "backups")
				} else {
					mustContain(t, "summary", out, warning+address+c.want+after)
				}
				mustNotContain(t, "summary", out, "hunter2", dataWarning)
				if strings.HasPrefix(name, "sensitive") {
					mustNotContain(t, "summary", out, "35", "7 days")
				}
			})
		}
	}
}
