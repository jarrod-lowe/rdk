package encryptionkey_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/dynamodbtable"
	"github.com/jarrod-lowe/rdk/internal/kind/eventbus"
	"github.com/jarrod-lowe/rdk/internal/kind/queue"
	"github.com/jarrod-lowe/rdk/internal/kind/s3bucket"
	"github.com/jarrod-lowe/rdk/internal/offer"
)

// Who reads gets to decrypt with the keys from before, and can write with none of them.
func TestWhatAConnectionGetsOfOldKeys(t *testing.T) {
	const old = `old_encryption_key_arns["a"] old_encryption_key_arns["b"]`
	for name, tc := range map[string]struct {
		store   kind.Target
		profile string
		with    []string // the actions and keys of each statement, with a key now
		without []string // and without one
		pairs   int      // the values that a function gets, with a key now
	}{
		"to read files":     {s3bucket.New(), "read-only", []string{"kms:Decrypt: encryption_key_arn " + old}, []string{"kms:Decrypt: " + old}, 3},
		"to do both":        {s3bucket.New(), "read-write", []string{"kms:Decrypt kms:GenerateDataKey: encryption_key_arn", "kms:Decrypt: " + old}, []string{"kms:Decrypt: " + old}, 3},
		"to write files":    {s3bucket.New(), "write-only", []string{"kms:Decrypt kms:GenerateDataKey: encryption_key_arn"}, nil, 1},
		"to add files":      {s3bucket.New(), "add-only", []string{"kms:Decrypt kms:GenerateDataKey: encryption_key_arn"}, nil, 1},
		"to read rows":      {dynamodbtable.New(), "read-only", []string{"kms:Decrypt: encryption_key_arn " + old}, []string{"kms:Decrypt: " + old}, 3},
		"to write rows":     {dynamodbtable.New(), "read-write", []string{"kms:Decrypt: encryption_key_arn " + old}, []string{"kms:Decrypt: " + old}, 3},
		"to send a message": {queue.New(), "send", []string{"kms:Decrypt kms:GenerateDataKey: encryption_key_arn"}, nil, 0},
	} {
		t.Run(name, func(t *testing.T) {
			get := func(attrs map[string]any) (statements []string, pairs int) {
				effects, err := tc.store.Effects("x", attrs, map[string]any{"profile": tc.profile}, nil, []offer.Capability{offer.KeyValue})
				if err != nil {
					t.Fatal(err)
				}
				for _, e := range effects {
					r, err := e.Render(func(output, _ string) string { return output })
					if err != nil {
						t.Fatal(err)
					}
					if p, ok := r.Policy(); ok && strings.HasPrefix(p.Actions[0], "kms:") {
						statements = append(statements, strings.Join(p.Actions, " ")+": "+strings.Join(p.Resources, " "))
						if len(p.Condition) != 1 || p.Condition[0].Keys[0].Name != "kms:ViaService" {
							t.Errorf("it holds not only through the store: %+v", p.Condition)
						}
					}
					if kv, ok := r.Pair(); ok && strings.Contains(kv.Key, "encryption_key") {
						pairs++
					}
				}
				return statements, pairs
			}
			attrs := map[string]any{"encryption_key": "ours", "old_encryption_keys": []string{"b", "a"}}
			if got, pairs := get(attrs); !reflect.DeepEqual(got, tc.with) || pairs != tc.pairs {
				t.Errorf("with a key it gets %q and %d values", got, pairs)
			}
			delete(attrs, "encryption_key")
			if got, _ := get(attrs); !reflect.DeepEqual(got, tc.without) {
				t.Errorf("without one it gets %q", got)
			}
		})
	}
}

// What each connection to a store gets of its key. Without a key it is as before there were any.
func TestWhatAConnectionGetsOfTheKey(t *testing.T) {
	const read, write = "kms:Decrypt", "kms:Decrypt kms:GenerateDataKey"
	for name, tc := range map[string]struct {
		store     kind.Target
		settings  map[string]any
		consumer  []offer.Capability
		want, via string
	}{
		"to read files":          {s3bucket.New(), map[string]any{"profile": "read-only"}, nil, read, "s3"},
		"to write files":         {s3bucket.New(), map[string]any{"profile": "write-only"}, nil, write, "s3"}, // for the parts of a large file
		"to add files":           {s3bucket.New(), map[string]any{"profile": "add-only"}, nil, write, "s3"},
		"to do both":             {s3bucket.New(), map[string]any{"profile": "read-write"}, nil, write, "s3"},
		"a CDN":                  {s3bucket.New(), map[string]any{}, []offer.Capability{offer.ServesFiles}, "", ""},
		"to read rows":           {dynamodbtable.New(), map[string]any{"profile": "read-only"}, nil, read, "dynamodb"},
		"to write rows":          {dynamodbtable.New(), map[string]any{"profile": "read-write"}, nil, read, "dynamodb"},
		"to send a message":      {queue.New(), map[string]any{"profile": "send"}, nil, write, "sqs"},
		"to send an event":       {eventbus.New(), map[string]any{}, nil, read, "events"},
		"a queue, which listens": {eventbus.New(), map[string]any{"events": []any{"closed"}}, []offer.Capability{offer.GetsEvents}, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			effects := func(attrs map[string]any) (out []offer.Rendered) {
				all, err := tc.store.Effects("x", attrs, tc.settings, nil, append(tc.consumer, offer.KeyValue))
				if err != nil {
					t.Fatal(err)
				}
				for _, e := range all {
					r, err := e.Render(func(output, _ string) string { return output })
					if err != nil {
						t.Fatal(err)
					}
					out = append(out, r)
				}
				return out
			}
			without, with := effects(nil), effects(map[string]any{"encryption_key": "ours"})
			var rest []offer.Rendered
			actions, via := "", ""
			for _, r := range with {
				p, isPolicy := r.Policy()
				switch kv, isPair := r.Pair(); {
				case isPolicy && strings.HasPrefix(p.Actions[0], "kms:"):
					if !reflect.DeepEqual(p.Resources, []string{"encryption_key_arn"}) {
						t.Errorf("it is for %v", p.Resources)
					}
					actions, via = strings.Join(p.Actions, " "), strings.TrimSuffix(p.Condition[0].Keys[0].Values[0], ".*.amazonaws.com")
				case isPair && kv.Key == "encryption_key_arn":
				default:
					rest = append(rest, r)
				}
			}
			if actions != tc.want || via != tc.via {
				t.Errorf("it gets %q through %q", actions, via)
			}
			if !reflect.DeepEqual(rest, without) {
				t.Errorf("besides the key it gets %+v, and without one %+v", rest, without)
			}
		})
	}
}
