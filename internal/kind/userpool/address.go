package userpool

import (
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// maxAddress is the longest address that Cognito takes, and maxAddresses how many of each
// kind one client may have:
// https://docs.aws.amazon.com/cognito-user-identity-pools/latest/APIReference/API_CreateUserPoolClient.html
const (
	maxAddress   = 1024
	maxAddresses = 100
)

// hostPattern is a host's name as a browser writes it. Cognito compares addresses letter
// by letter, so one with capitals, or letters outside ASCII, would never be matched.
var hostPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`)

// thisComputer is the hosts for which Cognito takes http.
var thisComputer = map[string]bool{"localhost": true, "127.0.0.1": true, "::1": true}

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
	case !goodHost(u.Host, host):
		return "has a host that a browser would write in another way, or not take", "write the host in lowercase letters, digits, dots and dashes"
	case !goodPort(u):
		return "has a port that is not a number from 1 to 65535", hintAddress
	case u.Scheme == "http" && !thisComputer[host]:
		return "is http, for another computer than the person's own", hintSecure
	}
	return "", ""
}

func goodHost(whole, host string) bool {
	if strings.HasPrefix(whole, "[") {
		ip, err := netip.ParseAddr(host)
		return err == nil && ip.String() == host && ip.Zone() == ""
	}
	return hostPattern.MatchString(host) && !strings.Contains(host, "..")
}

func goodPort(u *url.URL) bool {
	if strings.HasSuffix(u.Host, ":") {
		return false
	}
	if u.Port() == "" {
		return true
	}
	n, err := strconv.Atoi(u.Port())
	return err == nil && n >= 1 && n <= 65535
}
