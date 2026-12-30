package webaddress

import (
	"net/url"
	"testing"
)

func parsed(t *testing.T, address string) *url.URL {
	t.Helper()
	u, err := url.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestGoodHost(t *testing.T) {
	for host, want := range map[string]bool{
		"app.example.com": true, "localhost": true, "127.0.0.1": true, "[::1]": true, "a--b.example": true, "app.example.com:8080": true,
		"App.example.com": false, "-a.example": false, "a..example": false, "a.example.": false, "a_b.example": false, "[0:0::1]": false, "[::ffff:c000:201]": true, "[::ffff:192.0.2.1]": false, "é.example": false,
	} {
		if got := GoodHost(parsed(t, "https://"+host)); got != want {
			t.Errorf("%s: %v", host, got)
		}
	}
}

func TestGoodPort(t *testing.T) {
	for host, want := range map[string]bool{
		"a.example": true, "a.example:1": true, "a.example:65535": true, "[::1]:80": true,
		"a.example:": false, "a.example:0": false, "a.example:65536": false,
	} {
		if got := GoodPort(parsed(t, "https://"+host)); got != want {
			t.Errorf("%s: %v", host, got)
		}
	}
}

// Every host that may use http is on the person's own computer, and not the other way round.
func TestThePersonsOwnComputer(t *testing.T) {
	for host, want := range map[string]struct{ http, own bool }{
		"localhost": {true, true}, "127.0.0.1": {true, true}, "::1": {true, true},
		"127.0.0.2": {false, true}, "app.localhost": {false, true},
		"app.example.com": {}, "notlocalhost": {}, "localhost.example.com": {}, "10.0.0.1": {},
	} {
		if TakesHTTP(host) != want.http || ThisComputer(host) != want.own {
			t.Errorf("%s: %v, %v", host, TakesHTTP(host), ThisComputer(host))
		}
	}
}
