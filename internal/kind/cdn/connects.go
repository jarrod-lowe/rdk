package cdn

import (
	"fmt"
	"maps"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// What a CDN does as a consumer. It connects to the bucket whose files it serves, and to a zone if it has a
// domain name (DD-66). The bucket's served_by has to name the CDN back, which internal/apply checks.

// The kinds that a CDN connects to. Their packages are not imported, as nothing else of them is needed.
const (
	bucketKind = "s3-bucket"
	zoneKind   = "dns-zone"
)

// bucketAttr is where WithConnections puts the bucket. No field can have a name with a space.
const bucketAttr = "bucket served"

// Capabilities lists what a CDN can take from a connection.
func (Kind) Capabilities() []offer.Capability {
	return []offer.Capability{offer.DomainName, offer.ServesFiles}
}

// TargetKinds is what a CDN can connect to.
func (Kind) TargetKinds() []string { return []string{zoneKind, bucketKind} }

// WithConnections adds the bucket. With two it adds none, as nothing says which is meant: CheckLinks refuses that.
func (Kind) WithConnections(attrs map[string]any, to []emit.Connected) map[string]any {
	bucket := ""
	for _, c := range to {
		if c.Kind != bucketKind || c.Target == bucket {
			continue
		}
		if bucket != "" {
			return attrs
		}
		bucket = c.Target
	}
	if bucket == "" {
		return attrs
	}
	out := maps.Clone(attrs)
	out[bucketAttr] = bucket
	return out
}

// BucketOf is the bucket whose files a CDN serves. attrs have been through WithConnections. It is "" if the
// connections do not name one bucket, which the resolver reports.
func BucketOf(attrs map[string]any) string {
	bucket, _ := attrs[bucketAttr].(string)
	return bucket
}

// ConnectionField is where a CDN names its bucket.
func ConnectionField(bucket string) string { return "connections." + bucket }

// CheckLinks refuses a CDN without a bucket or with two. It also refuses a second name: a CDN has one of its
// own, and its other address redirects to it.
func (Kind) CheckLinks(links []emit.Connected) *schema.FieldError {
	var buckets, zones []string
	for _, l := range links {
		if l.Kind == bucketKind {
			buckets = append(buckets, l.Target)
		} else {
			zones = append(zones, l.Target)
		}
	}
	switch {
	case len(buckets) == 0:
		return &schema.FieldError{Code: diag.CodeConnectionMissing, Field: "connections",
			Summary: "the CDN connects to no bucket, so it has no files to serve",
			Hint:    "connect it to the bucket whose files are for everyone, as in site-files: [{}], and name the CDN in that bucket's served_by"}
	case len(buckets) > 1:
		return &schema.FieldError{Code: diag.CodeConnectionMultiple, Field: ConnectionField(buckets[1]),
			Summary: fmt.Sprintf("the CDN connects to the buckets %q and %q, and it serves the files of one", buckets[0], buckets[1]),
			Hint:    "keep one; for the other, make a CDN of its own"}
	case len(zones) > 1:
		return &schema.FieldError{Code: diag.CodeConnectionMultiple, Field: "connections." + zones[1],
			Summary: fmt.Sprintf("the CDN asks for names in %q and in %q, and a site has one name", zones[0], zones[1]),
			Hint:    "keep one. rdk cannot make a second name that redirects to it yet"}
	}
	return nil
}

// oldBucketField named the bucket before it was a connection.
const oldBucketField = "bucket"

// moved shows the bucket that a CDN had at the top level as the connection that it is now.
func moved(doc map[string]any) []schema.FieldError {
	v, ok := doc[oldBucketField]
	if !ok {
		return nil
	}
	bucket, ok := v.(string)
	if !ok {
		bucket = "<bucket>"
	}
	return []schema.FieldError{{Code: diag.CodeFieldMoved, Field: oldBucketField,
		Summary: oldBucketField + " is a connection of the CDN now, and no longer a field of its own",
		Hint:    "write it there, beside the one to a dns-zone if there is one:\n  connections:\n    " + bucket + ":\n      - {}"}}
}
