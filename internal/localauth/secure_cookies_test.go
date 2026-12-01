package localauth

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestSecureCookiesFollowTheTransportAndThePublicOrigin holds the one rule for
// the Secure flag on console session cookies. Loopback HTTP keeps a cookie the
// browser will hold. TLS, a forwarded https scheme, and the host of a
// configured https origin each mark the cookie Secure.
func TestSecureCookiesFollowTheTransportAndThePublicOrigin(t *testing.T) {
	request := func(host string, mutate func(*http.Request)) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "http://"+host+"/launch", nil)
		if mutate != nil {
			mutate(r)
		}
		return r
	}
	viaTLS := func(r *http.Request) { r.TLS = &tls.ConnectionState{} }
	forwarded := func(proto string) func(*http.Request) {
		return func(r *http.Request) { r.Header.Set("X-Forwarded-Proto", proto) }
	}

	public := NewGate(testToken(t, 1), "127.0.0.1")
	public.UsePublicOrigin(" https://Gateway.Example.com/ ")
	plainOrigin := NewGate(testToken(t, 1), "127.0.0.1")
	plainOrigin.UsePublicOrigin("http://gateway.example.com")
	unset := NewGate(testToken(t, 1), "127.0.0.1")
	var absent *Gate

	cases := []struct {
		name    string
		gate    *Gate
		request *http.Request
		want    bool
	}{
		{"loopback http without an origin", unset, request("127.0.0.1:7827", nil), false},
		{"tls listener", unset, request("127.0.0.1:7827", viaTLS), true},
		{"forwarded https", unset, request("127.0.0.1:7827", forwarded("https")), true},
		{"forwarded http", unset, request("127.0.0.1:7827", forwarded("http")), false},
		{"https origin host without a forwarded scheme", public, request("gateway.example.com", nil), true},
		{"https origin and a loopback launch", public, request("127.0.0.1:7827", nil), false},
		{"http origin host", plainOrigin, request("gateway.example.com", nil), false},
		{"no gate and plain http", absent, request("gateway.example.com", nil), false},
		{"no gate and tls", absent, request("gateway.example.com", viaTLS), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.gate.SecureCookies(tc.request))
		})
	}
}

// TestUsePublicOriginClearsOnAPlainOrigin keeps the rule from holding a stale
// https host after the composition root records an origin that is not https.
func TestUsePublicOriginClearsOnAPlainOrigin(t *testing.T) {
	gate := NewGate(testToken(t, 1), "127.0.0.1")
	gate.UsePublicOrigin("https://gateway.example.com")
	gate.UsePublicOrigin("")
	r := httptest.NewRequest(http.MethodGet, "http://gateway.example.com/launch", nil)
	assert.False(t, gate.SecureCookies(r))
}
