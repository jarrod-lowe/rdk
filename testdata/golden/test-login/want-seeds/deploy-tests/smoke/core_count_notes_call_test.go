// These are the tests of countNotes, a call of the API core. The pipeline runs them against each
// environment after it has deployed it. To run them yourself:
//
//	rdk-managed/pipeline/deploy-tests.sh <environment>
//
// rdk created this file once; from now on it is yours, and rdk will not touch it again. Change the
// tests, and add more. If you delete the file, rdk makes it again: to have no tests here, leave
// only the package line.
package smoke_test

import (
	"testing"

	"example.com/golden/rdk-managed/deploy-tests/smoke"
)

// The request gets past AWS, and the function does not fail. Its answer can be any other, such as
// the 501 of a call that is not written yet: to check more, use reply.Status and reply.JSON.
func TestCoreCountNotesAnswers(t *testing.T) {
	reply := smoke.Core(t).CountNotes(smoke.CoreCountNotesRequest{})
	reply.Answered()
}

// AWS refuses a request that is not signed, and the function never gets it.
func TestCoreCountNotesRefusesUnsigned(t *testing.T) {
	reply := smoke.Core(t).Unsigned().CountNotes(smoke.CoreCountNotesRequest{})
	reply.Refused()
}
