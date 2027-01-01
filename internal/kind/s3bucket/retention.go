package s3bucket

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/cors"
	"github.com/jarrod-lowe/rdk/internal/kind/encryptionkey"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

const (
	versionsField  = "versions"
	retentionField = retentionBlock + schema.PolicySuffix
	storageField   = storageBlock + schema.PolicySuffix
	lockField      = lockBlock + schema.PolicySuffix
	foldersField   = "folders"

	// What a policy calls them, and so the settings that it gives.
	retentionBlock = "retention"
	storageBlock   = "storage"
	lockBlock      = "lock"

	// RemoveAfter is the setting that removes current files by their age.
	RemoveAfter    = "remove_after_days"
	removeVersions = "remove_old_versions_after_days"
	class          = "class"

	// never is the word for files that are kept.
	never = "never"

	intelligentTiering = "intelligent-tiering"
	glacierInstant     = "glacier-instant"

	// rdk's own values. They are also the defaults in the module's variables.tf, which has
	// them for a bucket that no policy says anything of. A test compares the two.
	defaultVersions       = true
	defaultRemoveAfter    = never
	defaultRemoveVersions = 30
	defaultClass          = intelligentTiering
)

var oneDay, maxDays = 1, math.MaxInt32 // S3's own limits

// retention is what an entry under `retention` in a policy can set.
var retention = []schema.Field{
	{Name: RemoveAfter, Type: schema.IntType, LessSafe: schema.NoneLessSafe, Min: &oneDay, Max: &maxDays, Words: []string{never}, RdkDefault: defaultRemoveAfter,
		Description: "How many days after it was written a file is removed, or never. In a bucket with versions it is then an old version, and really gone when that is removed too.",
		Example:     "90"},
	{Name: removeVersions, Type: schema.IntType, LessSafe: schema.NoneLessSafe, Min: &oneDay, Max: &maxDays, Words: []string{never}, RdkDefault: defaultRemoveVersions,
		Description: "How many days after it was replaced or deleted an old version is removed, or never.",
		Example:     "30"},
}

// storage is what an entry under `storage` in a policy can set.
var storage = []schema.Field{
	{Name: class, Type: schema.StringType, LessSafe: schema.NoneLessSafe, Choices: []string{intelligentTiering, glacierInstant}, RdkDefault: defaultClass,
		Description: "Where files of 128 KB or more go from the first day: intelligent-tiering, or glacier-instant, which S3 cannot move them back from.",
		Example:     glacierInstant},
}

// A folder is the start of objects' names, without its last slash. It is fixed text, in a
// lifecycle rule and in an IAM policy, so it has nothing that is a pattern or a variable
// there. Nor has it what S3 advises against in a name, or a part that is empty, . or ..,
// which some programs change on the way.
const (
	folderChar = `[ !&'()+,.0-9:;=@A-Z_a-z-]`
	folderPart = `(\.{0,2}[ !&'()+,0-9:;=@A-Z_a-z-]` + folderChar + `*|\.{3}` + folderChar + `*)`

	folderPattern = `^` + folderPart + `(/` + folderPart + `)*$`
	folderHint    = "a folder such as mail or mail/sent: letters, digits, spaces and common punctuation, with no slash at the start or the end, no wildcard, and no part that is empty, . or .."

	// maxFolder leaves room for the words before it in a rule's name, which has 255.
	maxFolder = 200
)

// validate is the kind's schema.Kind.Validate hook.
func validate(attrs map[string]any) *schema.FieldError {
	if wrong := encryptionkey.CheckOld(attrs); wrong != nil {
		return wrong
	}
	folders, _ := attrs[foldersField].(map[string]any)
	for _, folder := range slices.Sorted(maps.Keys(folders)) {
		if len(folder) > maxFolder {
			field := foldersField + "." + folder
			return &schema.FieldError{Code: diag.CodeStringTooLong, Field: field,
				Summary: fmt.Sprintf("the folder in %q is %d characters long; the limit is %d", field, len(folder), maxFolder),
				Hint:    "shorten it"}
		}
	}
	return cors.Validate(attrs)
}

// CheckSettings refuses a folder that keeps files longer than what it is in, which is the
// bucket or another folder. S3 applies the rules of both and the shorter time holds, so
// the longer one would do nothing.
//
// It refuses a lock without versions (checkLock), and storage that a CDN would make expensive too (servedFromGlacier), and a page of the
// developer's own computer in prod (cors.CheckProd).
func (Kind) CheckSettings(attrs map[string]any, in []schema.Settings) []schema.FieldError {
	folders, _ := attrs[foldersField].(map[string]any)
	names := slices.Sorted(maps.Keys(folders))
	out := append(servedFromGlacier(attrs, in), cors.CheckProd(attrs, in)...)
	for _, folder := range names {
		entry, _ := folders[folder].(map[string]any)
		field := strings.Join([]string{foldersField, folder, retentionField}, ".")
		for _, s := range []struct{ setting, what string }{{RemoveAfter, "files"}, {removeVersions, "old versions"}} {
			// One error for each setting: the next environment would repeat it.
			for _, v := range in {
				own, ok := v.Get(foldersField, folder, s.setting)
				if !ok {
					continue // as in the rest of the bucket
				}
				than, days := "the bucket", v.Values[schema.SettingName(retentionBlock, s.setting)]
				for _, outer := range names {
					if d, ok := v.Get(foldersField, outer, s.setting); ok && strings.HasPrefix(folder, outer+"/") && longer(days, d) {
						than, days = fmt.Sprintf("the folder %s", outer), d
					}
				}
				if longer(own, days) {
					out = append(out, schema.FieldError{Code: diag.CodeFolderKeepsLonger, Field: field,
						Summary: fmt.Sprintf("%q is %q, which keeps %s %s %s, and %s keeps them %s", field, entry[retentionField], s.what, period(own), v.Where, than, period(days)),
						Hint:    fmt.Sprintf("S3 removes them at the shorter time, whatever the folder says. Choose a retention with a shorter %s, or without one, which is then as in the rest of the bucket", s.setting)})
					break
				}
			}
		}
	}
	return append(append(out, removedEarly(attrs, names, in)...), checkLock(attrs, names, in)...)
}

// servedFromGlacier refuses a CDN for files in Glacier Instant Retrieval, where a read costs
// about 23 times more.
func servedFromGlacier(attrs map[string]any, in []schema.Settings) []schema.FieldError {
	cdn, ok := attrs[ServedByField].(string)
	if !ok {
		return nil
	}
	var where []string
	for _, v := range in {
		if c, _ := v.Get(storageBlock, class); c == glacierInstant {
			where = append(where, v.Where)
		}
	}
	if len(where) == 0 {
		return nil
	}
	return []schema.FieldError{{Code: diag.CodeCDNStorage, Field: ServedByField,
		Summary: fmt.Sprintf("the CDN %q would serve this bucket's files from %s %s, where S3 charges about 23 times more for each read", cdn, glacierInstant, strings.Join(where, " and ")),
		Hint:    fmt.Sprintf("give the bucket a storage_policy whose class is %s, in every type of environment, or keep the CDN's files in a bucket of their own", intelligentTiering)}}
}

// glacierDays is what AWS charges for, at the least, for a file that has been in Glacier
// Instant Retrieval.
const glacierDays = 90

// removedEarly warns of files that go to Glacier Instant Retrieval and are gone before
// AWS stops charging for them. With versions, a file that is removed is an old version
// first, and is still charged for as it was.
func removedEarly(attrs map[string]any, folders []string, in []schema.Settings) []schema.FieldError {
	life := func(v schema.Settings, path ...string) int {
		at := func(setting string) int {
			d, _ := v.Get(append(slices.Clone(path), setting)...)
			return days(d)
		}
		total := at(RemoveAfter)
		if on, _ := v.Get(versionsField); on == true && total < math.MaxInt {
			old := at(removeVersions)
			if old == math.MaxInt {
				return old
			}
			total += old
		}
		return total
	}
	var out []schema.FieldError
	warn := func(field, what string, skip func(v schema.Settings, n int) bool, path ...string) {
		for _, v := range in {
			n := life(v, path...)
			if c, _ := v.Get(storageBlock, class); c != glacierInstant || n >= glacierDays || skip(v, n) {
				continue
			}
			out = append(out, schema.FieldError{Code: diag.CodeGlacierRemovedEarly, Field: field,
				Summary: fmt.Sprintf("%s go to %s on the first day and are gone %d days after they were written %s; AWS charges for at least %d days there", what, glacierInstant, n, v.Where, glacierDays),
				Hint:    "keep them longer, or use " + intelligentTiering + ", which has no such charge"})
			return
		}
	}
	field := storageField
	if _, ok := attrs[retentionField]; ok {
		field = retentionField
	}
	warn(field, "files", func(schema.Settings, int) bool { return false }, retentionBlock)
	for _, f := range folders {
		warn(strings.Join([]string{foldersField, f, retentionField}, "."), "files in the folder "+f,
			func(v schema.Settings, n int) bool { return n == life(v, retentionBlock) }, foldersField, f)
	}
	return out
}

// longer reports whether a keeps a file for longer than b. Each is a number of days, or
// never, or nil for one that is not known.
func longer(a, b any) bool {
	x, y := days(a), days(b)
	return x > y && b != nil
}

func days(v any) int {
	if n, ok := v.(int); ok {
		return n
	}
	return math.MaxInt
}

func period(v any) string {
	if n, ok := v.(int); ok {
		return fmt.Sprintf("for %d days", n)
	}
	return "for ever"
}
