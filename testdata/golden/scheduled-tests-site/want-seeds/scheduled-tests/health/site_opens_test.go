// This opens the site of the CDN site, as anybody can. A function in AWS runs it all the time, in every
// environment, as often as its policy says. Nobody runs it for a deployment.
//
// rdk created this file once; from now on it is yours, and rdk will not touch it again. Change the
// test, and add more. If you delete the file, rdk makes it again: to have no test here, leave
// only the package line.
package health_test

import (
	"testing"

	"example.com/golden/rdk-managed/scheduled-tests/health"
)

// The front page, which is the file index.html, is there for everyone: the status is 200, and it is a web page.
// No script runs, so this does not see whether the app in it works. If the site has no front page, ask for a
// file that it has, and check the Status of what Get returns.
func TestSiteOpens(t *testing.T) {
	health.Site(t).Get("/").Opened()
}
