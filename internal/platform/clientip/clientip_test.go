package clientip

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"testing"
)

func TestParse(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  []string
	}{
		{"", nil},
		{" 10.0.0.2, 10.1.0.8/24, 2001:db8::1, ::ffff:192.0.2.1, ::ffff:198.51.100.24/120 ", []string{"10.0.0.2/32", "10.1.0.0/24", "2001:db8::1/128", "192.0.2.1/32", "198.51.100.0/24"}},
	} {
		prefixes, err := Parse(tc.input)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, prefix := range prefixes {
			got = append(got, prefix.String())
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("Parse(%q): got %v, want %v", tc.input, got, tc.want)
		}
	}
	for _, input := range []string{"proxy.example", "10.0.0.1,", "fe80::1%eth0", "0.0.0.0/0", "::/0", "::ffff:0.0.0.0/96"} {
		if _, err := Parse(input); err == nil {
			t.Errorf("Parse(%q): expected error", input)
		}
	}
}

func TestMiddleware(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/24"), netip.MustParsePrefix("2001:db8:1::/48")}
	for _, tc := range []struct {
		name, peer, want string
		headers          []string
		noTrust          bool
	}{
		{"direct", "192.0.2.1:1234", "192.0.2.1:1234", []string{"198.51.100.20"}, false},
		{"no_trust", "10.0.0.1:1234", "10.0.0.1:1234", []string{"198.51.100.20"}, true},
		{"spoofed_first", "10.0.0.1:1234", "192.0.2.1:0", []string{"198.51.100.20, 192.0.2.1"}, false},
		{"two_proxies", "10.0.0.1:1234", "192.0.2.1:0", []string{"192.0.2.1", "10.0.0.2"}, false},
		{"ipv6", "[2001:db8:1::2]:1234", "[2001:db8:2::1]:0", []string{"2001:db8:2::1"}, false},
		{"mapped_ipv4", "[::ffff:10.0.0.1]:1234", "192.0.2.1:0", []string{"::ffff:192.0.2.1"}, false},
		{"malformed", "10.0.0.1:1234", "10.0.0.1:1234", []string{"192.0.2.1, invalid, 10.0.0.2"}, false},
		{"empty_value", "10.0.0.1:1234", "10.0.0.1:1234", []string{"192.0.2.1", ""}, false},
		{"all_trusted", "10.0.0.1:1234", "10.0.0.1:1234", []string{"10.0.0.2"}, false},
		{"no_header", "10.0.0.1:1234", "10.0.0.1:1234", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prefixes := trusted
			if tc.noTrust {
				prefixes = nil
			}
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = tc.peer
			for _, value := range tc.headers {
				req.Header.Add("X-Forwarded-For", value)
			}
			Middleware(prefixes)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				if r.RemoteAddr != tc.want {
					t.Errorf("RemoteAddr = %q, want %q", r.RemoteAddr, tc.want)
				}
			})).ServeHTTP(httptest.NewRecorder(), req)
		})
	}
}
