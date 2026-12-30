package apply

import (
	"fmt"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/cdn"
	"github.com/jarrod-lowe/rdk/internal/kind/s3bucket"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

// checkCDNs reports each cdn and s3-bucket of which one names the other, and is not named back. A
// CDN shows a bucket's files to everyone, so one wrong name must not be enough for that. A name
// that is no definition, or one of another kind, is the resolver's to report.
func checkCDNs(defs []parse.Definition) []diag.Diagnostic {
	bucketOf := map[string]string{} // by CDN
	cdnOf := map[string]string{}    // by bucket; "" for one that names none
	fileOf := map[string]string{}
	for _, d := range defs {
		switch d.Kind {
		case "cdn":
			bucketOf[d.Name], _ = d.Attrs[cdn.BucketField].(string)
		case "s3-bucket":
			cdnOf[d.Name], _ = d.Attrs[s3bucket.ServedByField].(string)
		}
		fileOf[d.Name] = DefsDir + "/" + d.File
	}
	var ds []diag.Diagnostic
	bad := func(d parse.Definition, field, summary, hint string) {
		ds = append(ds, diag.Diagnostic{Code: diag.CodeCDNBucket, File: d.File, Field: field, Summary: summary, Hint: hint})
	}
	for _, d := range defs {
		switch d.Kind {
		case "cdn":
			bucket := bucketOf[d.Name]
			named, isBucket := cdnOf[bucket]
			if !isBucket || named == d.Name {
				continue
			}
			const one = "a bucket has one CDN: name another bucket, or remove one of the two CDNs"
			if bucketOf[named] == bucket {
				bad(d, cdn.BucketField, fmt.Sprintf("%q is already the bucket of the CDN %q", bucket, named), one)
				continue
			}
			if other, shared := anotherCDN(defs, bucketOf, d.Name); shared {
				bad(d, cdn.BucketField, fmt.Sprintf("%q is also the bucket of the CDN %q", bucket, other), one)
				continue
			}
			bad(d, cdn.BucketField, fmt.Sprintf("the bucket %q does not name the CDN %q, which would show all its files to everyone", bucket, d.Name),
				fmt.Sprintf("if they are for everyone, put %s: %s in %s; if not, name another bucket", s3bucket.ServedByField, d.Name, fileOf[bucket]))
		case "s3-bucket":
			name := cdnOf[d.Name]
			bucket, isCDN := bucketOf[name]
			if !isCDN || bucket == d.Name {
				continue
			}
			bad(d, s3bucket.ServedByField, fmt.Sprintf("the CDN %q serves the files of %q, and not of this bucket", name, bucket),
				fmt.Sprintf("remove %s, or put %s: %s in %s", s3bucket.ServedByField, cdn.BucketField, d.Name, fileOf[name]))
		}
	}
	return ds
}

// anotherCDN is the first other CDN, in the order of defs, with the same bucket as the one with
// this name.
func anotherCDN(defs []parse.Definition, bucketOf map[string]string, name string) (string, bool) {
	for _, d := range defs {
		if d.Kind == "cdn" && d.Name != name && bucketOf[d.Name] == bucketOf[name] {
			return d.Name, true
		}
	}
	return "", false
}
