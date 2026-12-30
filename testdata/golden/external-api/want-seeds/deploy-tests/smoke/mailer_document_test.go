// This compares the OpenAPI document that the API mailer gives now with the copy in rdk-fetched/,
// which this project was checked with. The pipeline runs it against each environment after it has
// deployed it. To run it yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
//
// rdk created this file once; from now on it is yours, and rdk will not touch it again. Change the
// test, and add more. If you delete the file, rdk makes it again: to have no test here, leave
// only the package line.
package smoke_test

import (
	"testing"

	"example.com/golden/rdk-managed/deploy-tests/smoke"
)

// The calls that the definition names are as they were. Any other change is only a line in the log.
func TestMailerDocumentUnchanged(t *testing.T) {
	smoke.Mailer(t).DocumentUnchanged()
}
