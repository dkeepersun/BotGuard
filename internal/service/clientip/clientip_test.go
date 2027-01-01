package clientip

import (
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestResolve(t *testing.T) {
	r, err := New([]string{"10.0.0.0/8"})
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct{ remote, xff, want string }{
		"untrusted peer ignores header": {"203.0.113.9:1", "1.1.1.1", "203.0.113.9"},
		"trusted proxy":                 {"10.0.0.2:1", "198.51.100.7", "198.51.100.7"},
		"spoofed left entries":          {"10.0.0.2:1", "1.1.1.1, 198.51.100.7, 10.0.0.3", "198.51.100.7"},
		"malformed hop stops walk":      {"10.0.0.2:1", "198.51.100.7, junk", "10.0.0.2"},
		"no header":                     {"10.0.0.2:1", "", "10.0.0.2"},
	} {
		req := httptest.NewRequest("POST", "/", nil)
		req.RemoteAddr = c.remote
		if c.xff != "" {
			req.Header.Set("X-Forwarded-For", c.xff)
		}
		if got := r.Resolve(req); got != netip.MustParseAddr(c.want) {
			t.Errorf("%s: %s", name, got)
		}
	}
	if _, err := New([]string{"nope"}); err == nil {
		t.Fatal("bad CIDR accepted")
	}
}

func TestBucket(t *testing.T) {
	for in, want := range map[string]string{
		"2001:db8:1:2:3:4:5:6": "2001:db8:1:2::/64",
		"192.0.2.1":            "192.0.2.1",
		"::ffff:192.0.2.77":    "192.0.2.77",
		"::ffff:203.0.113.99":  "203.0.113.99",
	} {
		if got := Bucket(netip.MustParseAddr(in)); got != want {
			t.Fatalf("Bucket(%s) = %s, want %s", in, got, want)
		}
	}
	if got := Bucket(netip.Addr{}); got != "unknown" {
		t.Fatalf("Bucket(invalid) = %s, want unknown", got)
	}
}

func TestPrefix(t *testing.T) {
	for in, want := range map[string]string{
		"2001:db8:1:2:3:4:5:6": "2001:db8:1::/48",
		"2001:db8:1:ffff::1":   "2001:db8:1::/48",
		"192.0.2.77":           "192.0.2.0/24",
		"::ffff:192.0.2.77":    "192.0.2.0/24",
	} {
		if got := Prefix(netip.MustParseAddr(in)); got != want {
			t.Errorf("Prefix(%s) = %s, want %s", in, got, want)
		}
	}
	if Prefix(netip.Addr{}) != "unknown" {
		t.Error("invalid address")
	}
}

// One environment variable can carry the whole list, or nothing.
func TestNewAcceptsLists(t *testing.T) {
	r, err := New([]string{"", " 127.0.0.1 , 172.16.0.0/12,::1/128"})
	if err != nil || len(r.trusted) != 3 {
		t.Fatalf("%v %v", r, err)
	}
	for ip, want := range map[string]bool{"127.0.0.1": true, "127.0.0.2": false, "172.18.0.1": true, "::1": true, "192.0.2.1": false} {
		if got := r.isTrusted(netip.MustParseAddr(ip)); got != want {
			t.Errorf("%s: %v", ip, got)
		}
	}
	if r, err := New([]string{""}); err != nil || len(r.trusted) != 0 {
		t.Fatalf("empty: %v %v", r, err)
	}
	if _, err := New([]string{"127.0.0.1,nope"}); err == nil {
		t.Fatal("bad entry in a list accepted")
	}
}

// A private peer forwarding for others without being trusted is reported,
// but not on every request, and not for public peers or direct requests.
func TestWarnsAboutUntrustedProxy(t *testing.T) {
	r, _ := New(nil)
	var warned []string
	r.Warn = func(peer netip.Addr) { warned = append(warned, peer.String()) }
	send := func(remote, xff string) {
		req := httptest.NewRequest("POST", "/", nil)
		req.RemoteAddr = remote
		if xff != "" {
			req.Header.Set("X-Forwarded-For", xff)
		}
		r.Resolve(req)
	}
	send("203.0.113.9:1", "1.1.1.1")
	send("172.18.0.1:1", "")
	if len(warned) != 0 {
		t.Fatalf("%v", warned)
	}
	send("172.18.0.1:1", "198.51.100.7")
	send("172.18.0.1:1", "198.51.100.8")
	if len(warned) != 1 || warned[0] != "172.18.0.1" {
		t.Fatalf("%v", warned)
	}
}

func TestIsTrustedPeer(t *testing.T) {
	r, err := New([]string{"10.0.0.0/8, 127.0.0.1, ::1/128"})
	if err != nil {
		t.Fatal(err)
	}
	for remote, want := range map[string]bool{
		"10.1.2.3:443":           true,
		"127.0.0.1:8080":         true,
		"[::ffff:127.0.0.1]:900": true,
		"[::1]:8080":             true,
		"203.0.113.9:1234":       false,
		"not-an-addr":            false,
	} {
		req := httptest.NewRequest("POST", "/", nil)
		req.RemoteAddr = remote
		if got := r.IsTrustedPeer(req); got != want {
			t.Errorf("IsTrustedPeer(%q) = %v, want %v", remote, got, want)
		}
	}
	var nilResolver *Resolver
	if nilResolver.IsTrustedPeer(httptest.NewRequest("POST", "/", nil)) || r.IsTrustedPeer(nil) {
		t.Fatal("nil receiver or request must not be trusted")
	}
}
