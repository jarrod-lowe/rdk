// These are the tests of modifyThreads, a call of the API core. The pipeline runs them against each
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
	"example.com/golden/rdk-managed/deploytest"
)

// The request gets past AWS, and the function does not fail. This call can change something, so
// the test is off until you say what to send.
func TestCoreModifyThreadsAnswers(t *testing.T) {
	if deploytest.EnvironmentType(t) == deploytest.Prod {
		t.Skip("this test writes, so it doesn't run in prod")
	}
	t.Skip("fill in the request, then delete this line")
	reply := smoke.Core(t).ModifyThreads(smoke.CoreModifyThreadsRequest{})
	reply.Answered()
}

// AWS refuses a request that is not signed, and the function never gets it.
func TestCoreModifyThreadsRefusesUnsigned(t *testing.T) {
	reply := smoke.Core(t).Unsigned().ModifyThreads(smoke.CoreModifyThreadsRequest{})
	reply.Refused()
}
