// These are the tests of getThread, a call of the API core. The pipeline runs them against each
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
func TestCoreGetThreadAnswers(t *testing.T) {
	reply := smoke.Core(t).GetThread(smoke.CoreGetThreadRequest{Id: "example"})
	reply.Answered()
}

// AWS refuses a request that is not signed, and the function never gets it.
func TestCoreGetThreadRefusesUnsigned(t *testing.T) {
	reply := smoke.Core(t).Unsigned().GetThread(smoke.CoreGetThreadRequest{Id: "example"})
	reply.Refused()
}
