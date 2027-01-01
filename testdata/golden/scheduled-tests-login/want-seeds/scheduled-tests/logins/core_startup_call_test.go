// These are the tests of startup, a call of the API core. A function in AWS runs them all the time,
// in every environment, as often as its policy says. Nobody runs them for a deployment.
//
// rdk created this file once; from now on it is yours, and rdk will not touch it again. Change the
// tests, and add more. If you delete the file, rdk makes it again: to have no tests here, leave
// only the package line.
package logins_test

import (
	"testing"

	"example.com/golden/rdk-managed/scheduled-tests/logins"
)

// The request has a token of a test login. It gets past AWS, and the function does not fail. Its answer
// can be any other, such as the 501 of a call that is not written yet: to check more, use reply.Status
// and reply.JSON.
func TestCoreStartupAnswers(t *testing.T) {
	reply := logins.Core(t).LoggedInAs(logins.PeopleTester(t)).Startup(logins.CoreStartupRequest{})
	reply.Answered()
}

// AWS refuses a request that has no login token, and the function never gets it.
func TestCoreStartupRefusesNoLogin(t *testing.T) {
	reply := logins.Core(t).Unsigned().Startup(logins.CoreStartupRequest{})
	reply.Refused()
}
