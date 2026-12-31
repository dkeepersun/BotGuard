package domain

import (
	"net/netip"
	"testing"
	"time"
)

func TestNormalizeOrigin(t *testing.T) {
	for in, want := range map[string]string{
		"https://Example.COM":       "https://example.com",
		"https://example.com:443":   "https://example.com",
		"http://example.com:80/":    "http://example.com",
		"http://localhost:5173":     "http://localhost:5173",
		"https://[::1]:8443":        "https://[::1]:8443",
		"https://a.example.com:444": "https://a.example.com:444",
		"app://com.example.shop":    "app://com.example.shop",
		"APP://Com.Example.Shop/":   "app://com.example.shop",
		"app://cn.example.my_app":   "app://cn.example.my_app",
	} {
		if got, ok := NormalizeOrigin(in); !ok || got != want {
			t.Errorf("%s => %q %v, want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "null", "ftp://example.com", "https://example.com/path",
		"https://u:p@example.com", "https://example.com?x=1", "example.com", "https://",
		"app://", "app://com.example/path", "app://com.example:80", "app://.com.example", "app://com..example", "app://u@com.example"} {
		if got, ok := NormalizeOrigin(in); ok {
			t.Errorf("%q accepted as %q", in, got)
		}
	}
}

func TestNormalizeOriginPattern(t *testing.T) {
	for in, want := range map[string]string{
		"*":                          "*",
		"https://*.Example.COM":      "https://*.example.com",
		"https://*.example.com:443":  "https://*.example.com",
		"http://*.example.com:8080/": "http://*.example.com:8080",
		"https://*.shop.example.com": "https://*.shop.example.com",
		"https://Shop.Example.com":   "https://shop.example.com",
		"app://com.example.shop":     "app://com.example.shop",
	} {
		if got, ok := NormalizeOriginPattern(in); !ok || got != want {
			t.Errorf("%s => %q %v, want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "**", "*.example.com", "https://*", "https://*.com", "https://*.*.example.com",
		"https://a.*.example.com", "https://*example.com", "https://*.example.com/path", "ftp://*.example.com",
		"app://*.example", "https://*.[::1]", "https://*..example.com", "https://x*.example.com"} {
		if got, ok := NormalizeOriginPattern(in); ok {
			t.Errorf("%q accepted as %q", in, got)
		}
	}
}

func TestOriginMatches(t *testing.T) {
	cases := []struct {
		pattern, origin string
		want            bool
	}{
		{"*", "https://anything.test", true},
		{"*", "app://com.example.shop", true},
		{"https://shop.example.com", "https://shop.example.com", true},
		{"https://shop.example.com", "https://shop.example.com:8443", false},
		{"https://*.example.com", "https://a.example.com", true},
		{"https://*.example.com", "https://a.b.example.com", true},
		{"https://*.example.com", "https://example.com", false},
		{"https://*.example.com", "http://a.example.com", false},
		{"https://*.example.com", "https://a.example.com:8443", false},
		{"https://*.example.com", "https://aexample.com", false},
		{"https://*.example.com", "https://a.example.com.evil.test", false},
		{"https://*.example.com:8443", "https://a.example.com:8443", true},
		{"https://*.example.com:8443", "https://a.example.com", false},
	}
	for _, c := range cases {
		if got := OriginMatches(c.pattern, c.origin); got != c.want {
			t.Errorf("%s ~ %s = %v, want %v", c.pattern, c.origin, got, c.want)
		}
	}
}

func TestNormalizeCIDR(t *testing.T) {
	for in, want := range map[string]string{
		"203.0.113.5":         "203.0.113.5/32",
		" 203.0.113.5 ":       "203.0.113.5/32",
		"198.51.100.9/24":     "198.51.100.0/24",
		"2001:DB8::1":         "2001:db8::1/128",
		"2001:DB8:0:0::42/48": "2001:db8::/48",
		"::ffff:203.0.113.7":  "203.0.113.7/32",
		"0.0.0.0/0":           "0.0.0.0/0",
	} {
		got, ok := NormalizeCIDR(in)
		if !ok || got.String() != want {
			t.Errorf("NormalizeCIDR(%q) = %v %v, want %s", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "   ", "999.1.1.1", "203.0.113.5/33", "2001:db8::1/129", "fe80::1%eth0", "fe80::1%eth0/64", "::ffff:203.0.113.5/128", "https://example.com"} {
		if got, ok := NormalizeCIDR(in); ok {
			t.Errorf("NormalizeCIDR(%q) accepted as %v", in, got)
		}
	}
}

func TestAppMatchIPPrecedenceAndExpiry(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	past := now.Add(-time.Second)
	exact := now
	future := now.Add(time.Minute)

	mustCIDR := func(s string) netip.Prefix {
		p, ok := NormalizeCIDR(s)
		if !ok {
			t.Fatalf("bad cidr %s", s)
		}
		return p
	}

	// Block beats allow in both directions: narrow block inside broad allow,
	// and broad block overlapping narrow allow (listed after allow).
	app := &App{
		IPList: []ListEntry{
			{Prefix: mustCIDR("198.51.100.0/24"), Effect: ListAllow},
			{Prefix: mustCIDR("198.51.100.13"), Effect: ListBlock},
			{Prefix: mustCIDR("203.0.113.7"), Effect: ListAllow},
			{Prefix: mustCIDR("203.0.113.0/24"), Effect: ListBlock},
			{Prefix: mustCIDR("2001:db8:1::/48"), Effect: ListBlock, ExpiresAt: &past},
			{Prefix: mustCIDR("2001:db8:2::/48"), Effect: ListBlock, ExpiresAt: &exact},
			{Prefix: mustCIDR("2001:db8:3::/48"), Effect: ListAllow, ExpiresAt: &future},
		},
	}
	for ip, want := range map[string]string{
		"198.51.100.5":         ListAllow,
		"198.51.100.13":        ListBlock,
		"::ffff:198.51.100.13": ListBlock,
		"203.0.113.7":          ListBlock,
		"203.0.113.99":         ListBlock,
		"2001:db8:1::9":        "",
		"2001:db8:2::9":        "",
		"2001:db8:3::9":        ListAllow,
		"192.0.2.1":            "",
	} {
		if got := app.MatchIP(netip.MustParseAddr(ip), now); got != want {
			t.Errorf("MatchIP(%s) = %q, want %q", ip, got, want)
		}
	}
	if (*App)(nil).MatchIP(netip.MustParseAddr("192.0.2.1"), now) != "" {
		t.Fatal("nil app matched")
	}
	if app.MatchIP(netip.Addr{}, now) != "" {
		t.Fatal("invalid addr matched")
	}
}
