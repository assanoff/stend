package origin

import "testing"

// TestHostname: the name of the host of a request.
func TestHostname(t *testing.T) {
	tests := map[string]string{
		"LocalHost:7070":     "localhost",
		"localhost.":         "localhost",
		"[::1]:7070":         "::1",
		"[::1]":              "::1",
		"::1":                "::1",
		"B.Orders.Localhost": "b.orders.localhost",
		"":                   "",
	}
	for host, want := range tests {
		if got := Hostname(host); got != want {
			t.Errorf("Hostname(%q) = %q, want %q", host, got, want)
		}
	}
}

// TestPrivateHost: a name that somebody may register for a public site is not
// private, whatever it looks like.
func TestPrivateHost(t *testing.T) {
	tests := map[string]bool{
		"127.0.0.1:33400": true, "192.168.1.5": true, "[::1]:8081": true, "": true,
		"localhost:8081": true, "LOCALHOST.:8081": true, "stend:8081": true,
		"orders.localhost:7070": true, "b.orders.localhost": true,
		"laptop.local": true, "stend.corp.internal": true, "stend.test": true,
		"stend.staging.svc": true, "stend.staging.svc.cluster.local:8081": true,
		"evil.example.com": false, "evil.example.com:33400": false,
		"127.0.0.1.nip.io": false, "localhost.evil.com": false,
		"local.evil.com": false, "evillocal.com": false, "evil.com.": false,
		"stend.dev": false,
	}
	for host, want := range tests {
		if got := PrivateHost(host); got != want {
			t.Errorf("PrivateHost(%q) = %t, want %t", host, got, want)
		}
	}
}
