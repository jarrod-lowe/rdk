package apply

import (
	"fmt"
	"strings"
	"testing"
)

// The README says of events of step functions, and of what starts them, only what the project has.
func TestTheReadmeOfStepFunctionsWithEvents(t *testing.T) {
	readme := func(files map[string]string) string {
		files["rdk/dev.yaml"] = envYAML("dev", "dev", "dev")
		m := repoOf(t, files)
		if _, err := Run(m, "v"); err != nil {
			t.Fatal(err)
		}
		return fileText(t, m, "rdk-managed/README.md")
	}
	const queues, jobs, steps, outside = "## Events that queues get", "## Events that start jobs", "## Events that steps send", "## What starts jobs from outside the project"
	with, without := bothEnds(nil), bothEnds(map[string]string{"rdk/leaver.yaml": strings.Replace(bothEnds(nil)["rdk/leaver.yaml"], "steps: workflows", "starters: [{ rule: { default: a, prod: b } }]\nsteps: workflows", 1)})
	delete(without, "rdk/letters.yaml")
	plain := jobFiles(nil)
	for name, tt := range map[string]struct {
		files    map[string]string
		has, not []string
	}{
		"with a queue": {with, []string{queues, jobs, steps, "- `leaver` starts a job for `left` from `news`, if AWS's filter lets it through: `{\"id\":[{\"prefix\":\"a\"}]}`\n", "- `after` starts a job for `closed` from `news`\n",
			"- `leaver` sends `closed` to `news`\n", "- `letters` gets `told`, `closed` from `news`", "What \"Events that queues get\" says", "- A step function that gets events from a bus has two more", "- `people` sends `left` to `news`, for a row that is removed"}, []string{outside, "for a row that is sent", "### Events that started no job"}},
		"without one": {without, []string{jobs, steps, outside, "### Events that started no job", "<the step function's name in AWS>-replay", "--batch-configuration MaxBatchSize=1", "- The rule `a` starts `demo-dev-leaver` with the role `demo-dev-leaver-starter-",
			"**No administrator is asked to approve a starter"}, []string{queues, "the queue's name in AWS", "What \"Events that queues get\" says", "See that they are in the queue", "the rule b"}},
		"without any": {plain, []string{"## Alarms"}, []string{queues, jobs, steps, outside, "gets events from a bus has two more", "which the `starters` of"}},
	} {
		text := readme(tt.files)
		for _, want := range tt.has {
			if !strings.Contains(text, want) {
				t.Errorf("%s: the README has no %q", name, want)
			}
		}
		for _, not := range tt.not {
			if strings.Contains(text, not) {
				t.Errorf("%s: the README has %q", name, not)
			}
		}
	}
}

// Events carry data both ways, and rdk does not know that of what starts a job from outside.
func TestTheDataOfStepFunctionsWithEvents(t *testing.T) {
	classified := func(own string) map[string]string {
		files := bothEnds(map[string]string{"rdk/our-data.yaml": "kind: policy/data-classification\nname: our-data\ndescription: The data\nclassifications:\n  open: { description: Anyone's, regions: anywhere }\n  protected: { description: Mail, regions: anywhere }\n",
			"rdk/dev.yaml": envYAML("dev", "dev", "dev")})
		for name, text := range files {
			class := "protected"
			if name == "rdk/leaver.yaml" {
				class = own
				text = strings.Replace(text, "steps:", "starters: [{ rule: a }]\nsteps:", 1)
			}
			files[name] = strings.Replace(text, "description: d\n", "description: d\ndata_classification: "+class+"\n", 1)
		}
		return files
	}
	m := repoOf(t, classified("protected"))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	readme := fileText(t, m, "rdk-managed/README.md")
	for _, want := range []string{"- What starts a job from outside the project, which the `starters` of a step function name. rdk cannot know", "from a bus to a queue or a step function has only the project's own tags"} {
		if !strings.Contains(readme, want) {
			t.Errorf("the README has no %q", want)
		}
	}
	_, err := Run(repoOf(t, classified("open")), "v")
	if text := fmt.Sprint(err); !strings.Contains(text, "leaver.yaml") || !strings.Contains(text, "news") {
		t.Errorf("a step function for anyone's data gets events of mail: %v", err)
	}
}
