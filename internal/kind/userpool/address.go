package userpool

import (
	"net/url"
	"strings"
	"unicode"

	"github.com/jarrod-lowe/rdk/internal/kind/webaddress"
)

// maxAddress is the longest address that Cognito takes, and maxAddresses how many of each
// kind one client may have:
// https://docs.aws.amazon.com/cognito-user-identity-pools/latest/APIReference/API_CreateUserPoolClient.html
const (
	maxAddress   = 1024
	maxAddresses = 100
)

const (
	hintAddress = "write the whole address as the app uses it, such as https://app.example.com/callback, or http://localhost:8765/callback for an app on the person's own computer"
	hintSecure  = "use https. Cognito takes http only for localhost, 127.0.0.1 and [::1]"
)

// wrongAddress is why Cognito would refuse an address to send people to, and what to do.
// Both are empty if it would not.
func wrongAddress(address string) (why, hint string) {
	switch {
	case strings.ContainsFunc(address, func(r rune) bool { return unicode.IsSpace(r) || !unicode.IsPrint(r) }):
		return "has a space or a character that cannot be seen", hintAddress
	case strings.Contains(address, `\`):
		return `has a \`, hintAddress
	case strings.Contains(address, "*"):
		return "has a *, and Cognito compares whole addresses", "list each address"
	case strings.Contains(address, "#"):
		return "has a part after #", "leave out the # and what follows it"
	case !strings.HasPrefix(address, "https://") && !strings.HasPrefix(address, "http://"):
		return "does not start with https://", hintAddress
	}
	u, err := url.Parse(address)
	if err != nil {
		return "is not an address that a browser can open", hintAddress
	}
	host := u.Hostname()
	switch {
	case u.User != nil:
		return "has a user name before the host", "leave out what is before the @, and the @"
	case host == "":
		return "has no host", hintAddress
	case !webaddress.GoodHost(u):
		return "has a host that a browser would write in another way, or not take", "write the host in lowercase letters, digits, dots and dashes"
	case !webaddress.GoodPort(u):
		return "has a port that is not a number from 1 to 65535", hintAddress
	case u.Scheme == "http" && !webaddress.TakesHTTP(host):
		return "is http, for another computer than the person's own", hintSecure
	}
	return "", ""
}
