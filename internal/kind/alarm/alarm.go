// Package alarm is what the kinds whose modules make alarms have in common (DD-47): the
// setting for when they go off, and what their names must satisfy. It is not a kind.
package alarm

import (
	"fmt"

	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// EntriesIn is the block of a policy that says when the alarms go off.
const EntriesIn = "alarms"

// The most that a limit can be. AWS has no such numbers. These keep a slip from turning an
// alarm off: SQS keeps a message for 14 days, and nothing waits that long unseen on purpose.
const (
	maxCount   = 100_000
	maxMinutes = 7 * 24 * 60
)

func intp(n int) *int { return &n }

// PolicyField is alarm_policy, the field with which a definition asks for other limits. what
// is the kind in words, and rdks is what the default policy says.
func PolicyField(what, rdks string, limits ...schema.Field) schema.Field {
	return schema.Field{Name: schema.PolicyField("alarm"), Type: schema.IdentifierType, EntriesIn: EntriesIn, Entry: limits,
		Description: fmt.Sprintf("When the alarms that rdk makes for %s go off, by a name that a policy of yours defines. The default is a policy's. The default policy has an alarm for %s.", what, rdks),
		Example:     "relaxed"}
}

// Count is a limit that is a number of something: the alarm goes off at that many.
func Count(name string, rdks int, of string) schema.Field {
	return schema.Field{Name: name, Type: schema.IntType, LessSafe: schema.NoneLessSafe, Min: intp(1), Max: intp(maxCount), RdkDefault: rdks,
		Description: fmt.Sprintf("From how many %s there is an alarm.", of), Example: fmt.Sprint(rdks)}
}

// Minutes is a limit that is a time: the alarm goes off once something is that old.
func Minutes(name string, rdks int, of string) schema.Field {
	return schema.Field{Name: name, Type: schema.IntType, LessSafe: schema.NoneLessSafe, Min: intp(1), Max: intp(maxMinutes), RdkDefault: rdks,
		Description: fmt.Sprintf("After how many minutes there is an alarm for %s. At most 7 days.", of), Example: fmt.Sprint(rdks)}
}

// Need is the name of one alarm. The qualifier says which of the definition's alarms it is.
// CloudWatch takes up to 255 characters, and has one alarm of a name in each account and Region:
// https://docs.aws.amazon.com/AmazonCloudWatch/latest/APIReference/API_PutMetricAlarm.html
func Need(env naming.Environment, input, label, qualifier string) (naming.Need, error) {
	ns, err := naming.AWS("cloudwatch-alarm", env.Account, env.Region)
	return naming.Need{Input: input, Label: label, Namespace: ns, Qualifier: qualifier,
		Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: 255}}, err
}
