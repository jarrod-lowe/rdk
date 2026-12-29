package connect

import (
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// ofBucket is the limit own of a function, on a real bucket: what the connection's entries
// say, and what the limit's do.
func ofBucket(t *testing.T, connected, allowed []map[string]any) (string, []diag.Diagnostic) {
	t.Helper()
	entries := func(settings []map[string]any) []parse.Connection {
		var out []parse.Connection
		for i, s := range settings {
			c := conn("photos", s)
			c.Entry = i
			out = append(out, c)
		}
		return out
	}
	fn := def("lambda", "fn", "fn.yaml", entries(connected)...)
	fn.Attrs["input"], fn.Attrs["output"] = schema.TypeRef{AWS: "APIGatewayV2HTTPRequest"}, schema.TypeRef{AWS: "APIGatewayV2HTTPResponse"}
	fn.Limits = []parse.Limit{{Name: "own", Description: "d", Values: user("user"), Allow: entries(allowed)}}
	g, ds := Resolve([]parse.Definition{fn, def("s3-bucket", "photos", "p.yaml")}, Names{})
	ds = slicesWithout(ds, diag.CodeLimitPolicyUnchecked) // no names here
	if len(ds) > 0 {
		return "", ds
	}
	n, _ := g.Node("fn")
	return n.Limits[0].Policy, nil
}

type entries = []map[string]any

func TestThePolicyOfEachProfileInACallersFolder(t *testing.T) {
	const (
		start = `{"Version":"2012-10-17","Statement":[`
		in    = `"Resource":"${env:PHOTOS_BUCKET_ARN}/users/${user}/*"`
		list  = `{"Effect":"Allow","Action":"s3:ListBucket","Resource":"${env:PHOTOS_BUCKET_ARN}","Condition":{"StringLike":{"s3:prefix":"users/${user}/*"}}}`
	)
	for profile, want := range map[string]string{
		"read-only":  `{"Effect":"Allow","Action":"s3:GetObject",` + in + `},` + list,
		"write-only": `{"Effect":"Allow","Action":["s3:PutObject","s3:DeleteObject","s3:AbortMultipartUpload"],` + in + `}`,
		"read-write": `{"Effect":"Allow","Action":["s3:GetObject","s3:PutObject","s3:DeleteObject","s3:AbortMultipartUpload"],` + in + `},` + list,
		"add-only": `{"Effect":"Allow","Action":"s3:PutObject",` + in + `,"Condition":{"Null":{"s3:if-none-match":"false"}}},` +
			`{"Effect":"Allow","Action":"s3:PutObject",` + in + `,"Condition":{"Bool":{"s3:ObjectCreationOperation":"false"}}},` +
			`{"Effect":"Allow","Action":"s3:AbortMultipartUpload",` + in + `}`,
	} {
		same := entries{{"profile": profile, "folder": "users/${user}"}}
		// The connection is as wide, or has the same profile.
		for _, connected := range []entries{{{}}, {{"profile": profile}}, {{"profile": profile, "folder": "users"}}} {
			if got, ds := ofBucket(t, connected, same); got != start+want+"]}" {
				t.Errorf("%s on %v: %+v\n%s\nwant\n%s", profile, connected, ds, got, start+want+"]}")
			}
		}
	}
}

func TestALimitOnAConnectionWithFolders(t *testing.T) {
	const value = "users/${user}"
	uses := map[string]any{"profile": "read-only", "folder": value} // so that the value is used
	for name, c := range map[string]struct {
		connected, allowed entries
		says               string // "" if it is fine
	}{
		"narrower than a folder":             {entries{{"folder": "users"}}, entries{{"folder": value}}, ""},
		"equal to a folder":                  {entries{{"folder": "users"}}, entries{{"folder": "users"}, uses}, ""},
		"wider than a folder":                {entries{{"folder": "users/a"}, {"profile": "read-only", "folder": "users"}}, entries{{"folder": value}}, "allows s3:PutObject on less"},
		"the bucket, and not a folder":       {entries{{"folder": "users"}}, entries{{}, uses}, "on less"},
		"beside a folder":                    {entries{{"folder": "users"}}, entries{{"folder": "users2/${user}"}}, "on less"},
		"only begins like a folder":          {entries{{"folder": "users/a"}}, entries{{"folder": "users/${user}"}}, "on less"},
		"in one of two folders":              {entries{{"folder": "mail"}, {"folder": "users"}}, entries{{"folder": value}}, ""},
		"in each of two folders":             {entries{{"folder": "mail"}, {"folder": "users"}}, entries{{"folder": value}, {"folder": "mail/${user}"}}, ""},
		"with the profile of another folder": {entries{{"profile": "read-write", "folder": "mail"}, {"profile": "read-only", "folder": "users"}}, entries{{"profile": "read-write", "folder": value}}, "on less"},
		"writing where one can only add":     {entries{{"profile": "add-only", "folder": "users"}}, entries{{"profile": "write-only", "folder": value}}, "on less"},
		"adding where one can write":         {entries{{"profile": "write-only", "folder": "users"}}, entries{{"profile": "add-only", "folder": value}}, ""},
		"adding where one can only read":     {entries{{"profile": "read-only", "folder": "users"}}, entries{{"profile": "add-only", "folder": value}}, "does not allow s3:PutObject"},
		"listing where one can only write":   {entries{{"profile": "write-only"}}, entries{{"profile": "read-only", "folder": value}}, "does not allow s3:GetObject"},
	} {
		t.Run(name, func(t *testing.T) {
			_, ds := ofBucket(t, c.connected, c.allowed)
			if c.says == "" {
				if len(ds) > 0 {
					t.Errorf("%+v", ds)
				}
				return
			}
			if d := only(t, ds, diag.CodeLimitExceedsConnection); !strings.Contains(d.Summary, c.says) {
				t.Errorf("%+v", d)
			}
		})
	}
}

// The bucket's Statements uses a folder as it is. So nothing may come there that the
// setting's rule refuses, for a limit or for a connection.
func TestNoUnsafeFolderReachesAPolicy(t *testing.T) {
	for folder, code := range map[string]string{
		"users/${user}/":                      diag.CodeFieldBadFormat,
		"/users/${user}":                      diag.CodeFieldBadFormat,
		"users//${user}":                      diag.CodeFieldBadFormat,
		"users/../${user}":                    diag.CodeFieldBadFormat,
		"users/*/${user}":                     diag.CodeFieldBadFormat,
		"users/?/${user}":                     diag.CodeFieldBadFormat,
		"users/${user}*":                      diag.CodeFieldBadFormat,
		"users/$user/${user}":                 diag.CodeFieldBadFormat,
		"users/${us{er}/${user}":              diag.CodeTemplateSyntax,
		"${user}\"/x":                         diag.CodeFieldBadFormat,
		"${user}\n":                           diag.CodeFieldBadFormat,
		"${aws:username}/${user}":             diag.CodeLimitValueUndefined,
		"${}/${user}":                         diag.CodeLimitValueUndefined,
		"a${user}":                            diag.CodeLimitValueUnsafe,
		"${user}${user}":                      diag.CodeLimitValueUnsafe,
		strings.Repeat("a/", 100) + "${user}": diag.CodeStringTooLong,
	} {
		t.Run(folder, func(t *testing.T) {
			_, ds := ofBucket(t, entries{{}}, entries{{"folder": folder}})
			only(t, ds, code)
		})
	}
	// A connection has no caller, so it has no values either.
	_, ds := ofBucket(t, entries{{"folder": "users/${user}"}}, entries{{"folder": "users/${user}"}})
	only(t, ds, diag.CodeTemplateSyntax)
}

// Only the setting that has a rule for its text takes a value of the caller.
func TestWhatOfABucketTakesAValue(t *testing.T) {
	k, _ := kind.Lookup("s3-bucket")
	_, o, _ := kind.OfferOf(k, nil)
	for _, f := range o.Settings {
		if f.InLimit != (f.Name == "folder") || f.InLimit && (f.Pattern == "" || f.MaxLen == 0) {
			t.Errorf("%+v", f)
		}
	}
}
