// Package webaddress is what the kinds that take addresses of web pages check in the same
// way: the apps of a user pool (DD-42), and the pages that may use a bucket or an API
// (DD-57). It is not a kind.
package webaddress

import (
	"encoding/binary"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// hostPattern is a host's name as a browser writes it. AWS compares addresses letter
// by letter, so one with capitals, or letters outside ASCII, would never be matched.
var hostPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`)

// takeHTTP is the hosts of the person's own computer for which http is good enough.
var takeHTTP = map[string]bool{"localhost": true, "127.0.0.1": true, "::1": true}

// TakesHTTP reports whether an address with a host may be http: nothing leaves the
// person's own computer then. The host is as in url.URL.Hostname.
func TakesHTTP(host string) bool { return takeHTTP[host] }

// ThisComputer reports whether a host is always the computer that the browser is on. It has
// more than TakesHTTP: the rest of 127.0.0.0/8, and each name under localhost.
func ThisComputer(host string) bool {
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.IsLoopback()
	}
	return host == "localhost" || strings.HasSuffix(host, ".localhost")
}

// GoodHost reports whether the host of u is written as a browser writes it.
func GoodHost(u *url.URL) bool {
	host := u.Hostname()
	if strings.HasPrefix(u.Host, "[") {
		ip, err := netip.ParseAddr(host)
		if err != nil || ip.Zone() != "" {
			return false
		}
		if ip.Is4In6() { // Go ends this one like an IPv4 address, and a browser does not
			b := ip.As16()
			return host == fmt.Sprintf("::ffff:%x:%x", binary.BigEndian.Uint16(b[12:]), binary.BigEndian.Uint16(b[14:]))
		}
		return ip.String() == host
	}
	return hostPattern.MatchString(host) && !strings.Contains(host, "..")
}

// GoodPort reports whether u has no port, or one that there can be.
func GoodPort(u *url.URL) bool {
	if strings.HasSuffix(u.Host, ":") {
		return false
	}
	if u.Port() == "" {
		return true
	}
	n, err := strconv.Atoi(u.Port())
	return err == nil && n >= 1 && n <= 65535
}
