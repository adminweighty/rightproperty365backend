package httpx

import (
	"net/http"
	"net/netip"
	"testing"
)

func TestClientIP(t *testing.T) {
	t.Cleanup(func() { SetTrustedProxies(nil) })
	req := func(peer string, forwarded ...string) *http.Request {
		r, _ := http.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = peer
		for _, f := range forwarded {
			r.Header.Add("X-Forwarded-For", f)
		}
		return r
	}

	// Nobody trusted: the header is never read.
	SetTrustedProxies(nil)
	if got := ClientIP(req("10.42.0.7:5000", "203.0.113.9")); got != "10.42.0.7" {
		t.Fatalf("no trusted proxies: got %s", got)
	}

	SetTrustedProxies([]netip.Prefix{netip.MustParsePrefix("10.42.0.0/16"), netip.MustParsePrefix("192.0.2.10/32")})
	for name, tc := range map[string]struct {
		r    *http.Request
		want string
	}{
		"through the proxy":           {req("10.42.0.7:5000", "203.0.113.9"), "203.0.113.9"},
		"two of our proxies":          {req("10.42.0.7:5000", "203.0.113.9, 192.0.2.10"), "203.0.113.9"},
		"client wrote its own header": {req("10.42.0.7:5000", "1.2.3.4, 203.0.113.9"), "203.0.113.9"},
		"header in two lines":         {req("10.42.0.7:5000", "1.2.3.4", "203.0.113.9"), "203.0.113.9"},
		"not from a proxy":            {req("203.0.113.50:5000", "1.2.3.4"), "203.0.113.50"},
		"proxy without a header":      {req("10.42.0.7:5000"), "10.42.0.7"},
		"only proxies in the header":  {req("10.42.0.7:5000", "10.42.0.9"), "10.42.0.7"},
		"junk in the header":          {req("10.42.0.7:5000", "203.0.113.9, nonsense"), "10.42.0.7"},
		"IPv6 client":                 {req("10.42.0.7:5000", "2001:db8::1"), "2001:db8::1"},
		"IPv4-mapped peer":            {req("[::ffff:10.42.0.7]:5000", "203.0.113.9"), "203.0.113.9"},
	} {
		if got := ClientIP(tc.r); got != tc.want {
			t.Errorf("%s: got %s, want %s", name, got, tc.want)
		}
	}
}
