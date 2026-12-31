package main

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStart(t *testing.T) {
	dir := t.TempDir()
	settings := func(text string) {
		if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	env := map[string]string{"LAMBDA_TASK_ROOT": dir, "AWS_REGION": "ap-southeast-2", "WAITING_QUEUE": "w", "UNSENT_QUEUE": "u",
		"BUSES": `{"events":"arn"}`, "KEEP_TRYING": `{"events/a":5}`}
	get := func(name string) string { return env[name] }
	if _, err := start(get, slog.New(slog.DiscardHandler)); err == nil {
		t.Error("it starts without settings")
	}
	settings(`{"partition_key":"PK","events":[{"event":"a","bus":"events","on":["added"],"reshape":{"fields":{"x":{"fixed":{"N":"1"}}}}}]}`)
	r, err := start(get, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Settings.Events) != 1 || r.Settings.Events[0].Shape.Fields["x"].Fixed.Text != "1" || r.Places.Buses["events"] != "arn" || r.Places.KeepTrying["events/a"] != 5 || r.Bus == nil || r.Queues == nil {
		t.Errorf("the relay is %+v", r)
	}
	for name, bad := range map[string]string{"BUSES": "", "KEEP_TRYING": "x", "WAITING_QUEUE": "", "UNSENT_QUEUE": ""} {
		good := env[name]
		env[name] = bad
		if _, err := start(get, slog.New(slog.DiscardHandler)); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("with %s wrong: %v", name, err)
		}
		env[name] = good
	}
}
