package apply

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	pathpkg "path"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/encryptionkey"
	"github.com/jarrod-lowe/rdk/internal/kind/s3bucket"
	"github.com/jarrod-lowe/rdk/internal/kind/typescript"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/settings"
)

// checkAppBuckets reports each app whose bucket is not for it alone, or would lose the app
// (DD-59). The pipeline marks everything in the bucket that is not of the app's newest version, and
// deletes it in time. So another app, or what a function writes, would be lost, and a function could
// change the app. A name that is no bucket is the resolver's to report.
func checkAppBuckets(defs []parse.Definition, graph connect.Graph, given settings.Table, envs []naming.Environment) []diag.Diagnostic {
	buckets, files := map[string]parse.Definition{}, map[string]string{}
	for _, d := range defs {
		if d.Kind == "s3-bucket" {
			buckets[d.Name] = d
		}
		files[d.Name] = DefsDir + "/" + d.File
	}
	var ds []diag.Diagnostic
	appOf := map[string]string{} // by bucket
	for _, d := range defs {
		k, _ := kind.Lookup(d.Kind)
		t, ok := k.(kind.TypeScriptApp)
		if !ok {
			continue
		}
		app, ok := t.PublishedApp(d.Attrs)
		bucket, isBucket := buckets[app.Bucket]
		if !ok || !isBucket {
			continue
		}
		bad := func(code, summary, hint string) {
			ds = append(ds, diag.Diagnostic{Code: code, File: d.File, Field: typescript.BucketField, Summary: summary, Hint: hint})
		}
		if other, shared := appOf[app.Bucket]; shared {
			bad(diag.CodeAppBucketShared, fmt.Sprintf("%q is also the bucket of the app %q, and each deployment of one would replace the other", app.Bucket, other),
				"give each app a bucket of its own")
			continue
		}
		appOf[app.Bucket] = d.Name
		node, _ := graph.Node(app.Bucket)
		for _, w := range writers(node) {
			bad(diag.CodeAppBucketWritten, fmt.Sprintf("%q can write to the bucket %q (its connection has the profile %s), and so change the app. The pipeline would also delete what it writes there", w.name, app.Bucket, w.profile),
				fmt.Sprintf("use the profile %s for that connection in %s, or another bucket for one of the two", s3bucket.ProfileReadOnly, files[w.name]))
		}
		if summary, hint, removes := removesFiles(bucket, given, typesOf(envs)); removes {
			bad(diag.CodeAppBucketRemoves, summary, hint)
		}
		// S3 asks for the use of the key of whoever puts a file there, and the deploy role has that for no bucket (DD-84).
		if key := encryptionkey.Of(bucket.Attrs); key != "" {
			bad(diag.CodeAppBucketKey, fmt.Sprintf("the bucket %q has the encryption key %q, and the pipeline, which puts the app's files there, may not use it", app.Bucket, key),
				fmt.Sprintf("remove %s from %s. What is published there is for everyone who can open the app", schema.EncryptionKey, files[app.Bucket]))
		}
	}
	return ds
}

type writer struct{ name, profile string }

// writers is what is connected to a bucket and may do more than read in it, each once, by name.
func writers(bucket connect.Node) []writer {
	var out []writer
	for _, in := range bucket.In {
		profile, _ := in.Settings[s3bucket.ProfileSetting].(string) // a CDN's connection has none
		if in.Edge.Data != offer.DataToConsumer && !slices.ContainsFunc(out, func(w writer) bool { return w.name == in.Consumer }) {
			out = append(out, writer{in.Consumer, profile})
		}
	}
	return out
}

// removesFiles says whether S3 would remove current files of a bucket by their age, in any type of
// environment. An app that nobody deploys for that long would be gone. One reason is enough.
func removesFiles(bucket parse.Definition, given settings.Table, types []string) (summary, hint string, removes bool) {
	for _, s := range given.All(bucket.Name) {
		if s.Path[len(s.Path)-1] != s3bucket.RemoveAfter {
			continue
		}
		byReason := map[string][]string{} // the types of environment, by what is wrong in them
		for _, typ := range types {
			v := given.Why(bucket, s, typ)[0]
			if days, ok := v.Value.(int); ok {
				reason := fmt.Sprintf("%d days after they were written (%s)", days, v.Source.Says(DefsDir)+v.Source.ByDefault(DefsDir))
				byReason[reason] = append(byReason[reason], typ)
			}
		}
		if len(byReason) == 0 {
			continue
		}
		where := ""
		if len(s.Path) == 3 {
			where = " in the folder " + s.Path[1]
		}
		var parts []string
		for _, reason := range slices.Sorted(maps.Keys(byReason)) {
			word := "type"
			if len(byReason[reason]) > 1 {
				word = "types"
			}
			parts = append(parts, fmt.Sprintf("%s, in environments of the %s %s", reason, word, settings.And(byReason[reason])))
		}
		return fmt.Sprintf("the bucket %q removes its files%s %s. That would delete the app while people use it", bucket.Name, where, strings.Join(parts, "; and ")),
			fmt.Sprintf("give the bucket a retention_policy with %s: never, and no folder with a shorter one. The pipeline deletes the files of old versions by itself, after the app's keep_old_files_days", s3bucket.RemoveAfter), true
	}
	return "", "", false
}

// checkAppSamples reports each app with settings that has no sample of them, which every deployment
// compares the settings with. A new app gets one with its other files. rdk adds no file to an app
// that is there, as that is the user's.
func checkAppSamples(store repofs.Store, defs []parse.Definition) []diag.Diagnostic {
	var ds []diag.Diagnostic
	for _, d := range defs {
		k, _ := kind.Lookup(d.Kind)
		t, ok := k.(kind.TypeScriptApp)
		if !ok {
			continue
		}
		if app, _ := t.PublishedApp(d.Attrs); app.Settings == nil {
			continue
		}
		dir := pathpkg.Join(typescript.Dir, d.Name)
		if _, err := store.ReadDir(dir); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		file := pathpkg.Join(dir, typescript.SampleFile)
		_, err := store.ReadFile(file)
		if err == nil {
			continue
		}
		summary := fmt.Sprintf("the app has settings, and there is no %s to compare them with", file)
		if !errors.Is(err, fs.ErrNotExist) {
			summary = fmt.Sprintf("cannot read %s: %v", file, err)
		}
		ds = append(ds, diag.Diagnostic{Code: diag.CodeAppSampleMissing, File: d.File, Field: typescript.SourceField, Summary: summary,
			Hint: `write that file: a JSON object with every field that the app needs, and invented values, such as { "api_url": "https://api.example.com" }`})
	}
	return ds
}
