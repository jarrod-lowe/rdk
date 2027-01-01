// These are the tests of modifyThreads, a call of the API core. A function in AWS runs them all the time,
// in every environment, as often as its policy says. Nobody runs them for a deployment.
//
// rdk created this file once; from now on it is yours, and rdk will not touch it again. Change the
// tests, and add more. If you delete the file, rdk makes it again: to have no tests here, leave
// only the package line.
package health_test

import (
	"testing"

	"example.com/golden/rdk-managed/deploytest"
	"example.com/golden/rdk-managed/scheduled-tests/health"
)

// The request gets past AWS, and the function does not fail. This call can change something, so
// the test is off until you say what to send.
//
// This test runs all the time. If you switch it on, make it clear up after itself: whatever it leaves
// behind piles up with each run.
func TestCoreModifyThreadsAnswers(t *testing.T) {
	if deploytest.EnvironmentType(t) == deploytest.Prod {
		t.Skip("this test writes, so it doesn't run in prod")
	}
	t.Skip("fill in the request, then delete this line")
	reply := health.Core(t).ModifyThreads(health.CoreModifyThreadsRequest{})
	reply.Answered()
}

// AWS refuses a request that is not signed, and the function never gets it.
func TestCoreModifyThreadsRefusesUnsigned(t *testing.T) {
	reply := health.Core(t).Unsigned().ModifyThreads(health.CoreModifyThreadsRequest{})
	reply.Refused()
}
