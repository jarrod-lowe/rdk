package s3bucket

import (
	"fmt"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

const (
	lockMode = "mode"
	lockDays = "days"

	disabled   = "disabled"
	governance = "governance"
	compliance = "compliance"
)

// maxLock is the longest that S3 can lock a file, which is 100 years:
// https://docs.aws.amazon.com/AmazonS3/latest/userguide/object-lock-managing.html
var maxLock = 36500

// lock is what an entry under `lock` in a policy can set (DD-74). An entry must say its mode to lock
// anything, so that one with only days is an error and not a bucket without a lock.
var lock = []schema.Field{
	{Name: lockMode, Type: schema.StringType, LessSafe: schema.NoneLessSafe, Choices: []string{disabled, governance, compliance}, RdkDefault: disabled,
		Description: "How strict the lock is. disabled: none. governance: only someone who may bypass it, and asks to, can delete a file early. The S3 console asks by itself. compliance: nobody can, not even the root user.",
		Example:     governance},
	{Name: lockDays, Type: schema.IntType, LessSafe: schema.NoneLessSafe, Required: true, Min: &oneDay, Max: &maxLock,
		When:        &schema.When{Setting: lockMode, Not: disabled},
		Description: "How many days after it was written a file stays locked. It is for files written from then on: a file keeps the lock that it got.",
		Example:     "30"},
}

// checkLock refuses a lock on a bucket without versions, which S3 cannot do. And it warns where a
// time for old versions is shorter than the lock: S3 then keeps those for longer than
// the retention says. A file that is removed by its age is an old version first, so that
// time says it for those too.
func checkLock(attrs map[string]any, folders []string, in []schema.Settings) []schema.FieldError {
	var out []schema.FieldError
	for _, v := range in {
		mode, _ := v.Get(lockBlock, lockMode)
		if on, _ := v.Get(versionsField); on == false && (mode == governance || mode == compliance) {
			return []schema.FieldError{{Code: diag.CodeLockWithoutVersions, Field: versionsField,
				Summary: fmt.Sprintf("%q is false, and the bucket has a lock %s, which only works with versions", versionsField, v.Where),
				Hint:    fmt.Sprintf("remove %s, or give the bucket a %s whose %s is %s", versionsField, lockField, lockMode, disabled)}}
		}
	}
	warn := func(field, what string, skip func(old int, v schema.Settings) bool, path ...string) bool {
		for _, v := range in {
			d, _ := v.Get(append(path, removeVersions)...)
			locked, _ := v.Get(lockBlock, lockDays)
			old, is := d.(int)
			n, has := locked.(int)
			if !is || !has || old >= n || skip(old, v) {
				continue
			}
			out = append(out, schema.FieldError{Code: diag.CodeLockOutlastsRetention, Field: field,
				Summary: fmt.Sprintf("old versions of %s should be removed after %s %s, and their lock can last for longer: S3 keeps each until %s after it was written", what, inDays(old), v.Where, inDays(n)),
				Hint:    fmt.Sprintf("nothing is lost, but it costs more. Give %s at least as many days as the lock has, or make the lock shorter", removeVersions)})
			return true
		}
		return false
	}
	field := lockField
	if _, ok := attrs[retentionField]; ok {
		field = retentionField
	}
	warn(field, "files", func(int, schema.Settings) bool { return false }, retentionBlock)
	for _, f := range folders {
		warn(strings.Join([]string{foldersField, f, retentionField}, "."), "files in the folder "+f, func(old int, v schema.Settings) bool {
			rest, _ := v.Get(retentionBlock, removeVersions)
			return rest == old
		}, foldersField, f)
	}
	return out
}

func inDays(n int) string {
	if n == 1 {
		return "1 day"
	}
	return fmt.Sprintf("%d days", n)
}
