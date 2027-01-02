package scheduledtests

import "github.com/jarrod-lowe/rdk/internal/schema"

// catalogueText is the start of the README's section, whose definitions follow.
const catalogueText = "AWS runs these tests all the time, in every environment: a schedule starts a function, which runs the\n" +
	"tests of one definition once. The pipeline builds and checks them like your other code.\n\n" +
	"The default policy runs them every " + defaultEveryProd + " in production and every " + defaultEvery + " elsewhere, and tests that connect to a\n" +
	"test login every " + defaultEveryLogin + " everywhere. \"Settings from policies\" has what is different here, if anything is.\n\n" +
	"- **A run fails** if a test fails or the tests do not get to their end, if there are no tests, or if all of them were\n" +
	"  skipped. Only in production may all be skipped. A run that fails is not tried again: the next one is soon.\n" +
	"- **The alarm goes off** when enough runs in a row failed (`alarm.failures_in_a_row`), which is when none passed for\n" +
	"  as long as so many take. It is over as soon as one passes.\n" +
	"- **INSUFFICIENT_DATA** in place of an alarm means that the tests do not run at all, so nothing says whether all is\n" +
	"  well. That is a message too. A new alarm has that state until the first run.\n" +
	"- **Those that call an API of this project test new code too.** During a rollout the pipeline starts them in a\n" +
	"  second function, which calls the new versions. If they fail twice there, the new code gets no calls. That\n" +
	"  function has a log of its own, and the alarm does not count it.\n" +
	"- **The function's log has what the tests print,** for as long as `$logs.keep_days` says. rdk's own code\n" +
	"  prints no token and no secret there, so print none either.\n" +
	"- **A test that writes does so with every run,** so it has to clear up after itself. The test that rdk writes for\n" +
	"  a call that can change something is skipped until you say what it sends, and always in production.\n" +
	"- **The first test of a site** asks for the front page, as anybody can, and wants the status 200 and a web page. It\n" +
	"  is no browser, and follows no redirect. For a new site it fails until something is published there.\n" +
	"- **Only the files of a `testdata` directory** beside the tests go to AWS with them. A test can read no others.\n\n" +
	"To run the tests at once, start the function in AWS's Lambda console with any test event. To stop them, disable the\n" +
	"schedule in the EventBridge Scheduler console. The next deployment switches it on again."

// Catalogue is the README's list of these tests.
func (Kind) Catalogue() (title, item, text string) {
	return "Tests that run all the time", "Tests", catalogueText
}

// CatalogueItem is what the README says of one definition.
func (Kind) CatalogueItem(attrs map[string]any) []schema.Fact {
	name, _ := attrs["name"].(string)
	most := "2 minutes"
	if logsIn(attrs) {
		most = "8 minutes, as the tests log in, and may have to wait for another run that does"
	}
	newCode := "no, as they call no API of this project"
	if (Kind{}).TestsNewVersions(attrs) {
		newCode = "yes"
	}
	return []schema.Fact{{Name: "Files", Value: Dir + "/" + name + "/", Code: true}, {Name: "Longest run", Value: most}, {Name: "Test new code", Value: newCode}}
}
