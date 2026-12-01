package identity

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/stretchr/testify/require"
)

const (
	fakeClientID     = "starport-client"
	fakeClientSecret = "starport-secret"
	fakeKeyID        = "fake-key-1"
	fakeGatewayBase  = "http://localhost:7827"
)

// fakeIssuer is an in-process OpenID Connect issuer with its own signing key
// and JWKS. It checks the client secret and the PKCE verifier like a real
// issuer, and a test can change the ID token it signs.
type fakeIssuer struct {
	t      *testing.T
	server *httptest.Server
	key    *rsa.PrivateKey

	mu sync.Mutex
	// claims holds the person the issuer vouches for.
	claims map[string]any
	// tamper changes the claims of the next token after the defaults.
	tamper func(claims map[string]any)
	// signer replaces the issuer's own key, which forges the signature.
	signer *rsa.PrivateKey
	codes  map[string]authorization
	// lastAuthorize is the query of the last authorization request.
	lastAuthorize url.Values

	tokenRequests atomic.Int32
}

type authorization struct {
	nonce     string
	challenge string
}

func newFakeIssuer(t *testing.T, claims map[string]any) *fakeIssuer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	issuer := &fakeIssuer{t: t, key: key, claims: claims, codes: map[string]authorization{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", issuer.discovery)
	mux.HandleFunc("GET /keys", issuer.keys)
	mux.HandleFunc("GET /authorize", issuer.authorize)
	mux.HandleFunc("POST /token", issuer.token)
	issuer.server = httptest.NewServer(mux)
	t.Cleanup(issuer.server.Close)
	return issuer
}

func (f *fakeIssuer) url() string { return f.server.URL }

func (f *fakeIssuer) discovery(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"issuer":                                f.url(),
		"authorization_endpoint":                f.url() + "/authorize",
		"token_endpoint":                        f.url() + "/token",
		"jwks_uri":                              f.url() + "/keys",
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"code_challenge_methods_supported":      []string{"S256"},
	})
}

func (f *fakeIssuer) keys(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{
		Key: &f.key.PublicKey, KeyID: fakeKeyID, Algorithm: string(jose.RS256), Use: "sig",
	}}})
}

// authorize plays the issuer's consent page: it records the request and
// sends the browser back to the callback with a fresh code.
func (f *fakeIssuer) authorize(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	f.mu.Lock()
	f.lastAuthorize = query
	code := "code-" + randomTestToken(f.t)
	f.codes[code] = authorization{nonce: query.Get("nonce"), challenge: query.Get("code_challenge")}
	f.mu.Unlock()
	back := query.Get("redirect_uri") + "?code=" + url.QueryEscape(code) +
		"&state=" + url.QueryEscape(query.Get("state"))
	http.Redirect(w, r, back, http.StatusFound)
}

// token exchanges a code once, after it checks the client secret and the
// PKCE verifier against the challenge from authorize.
func (f *fakeIssuer) token(w http.ResponseWriter, r *http.Request) {
	f.tokenRequests.Add(1)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	id, secret, basic := r.BasicAuth()
	if !basic {
		id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	if id != fakeClientID || secret != fakeClientSecret {
		writeTokenError(w, http.StatusUnauthorized, "invalid_client")
		return
	}
	f.mu.Lock()
	grant, found := f.codes[r.PostForm.Get("code")]
	delete(f.codes, r.PostForm.Get("code"))
	claims := maps.Clone(f.claims)
	tamper, signer := f.tamper, f.signer
	f.mu.Unlock()
	digest := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	if !found || base64.RawURLEncoding.EncodeToString(digest[:]) != grant.challenge {
		writeTokenError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	now := time.Now()
	claims["iss"] = f.url()
	claims["aud"] = fakeClientID
	claims["iat"] = now.Unix()
	claims["exp"] = now.Add(5 * time.Minute).Unix()
	claims["nonce"] = grant.nonce
	if tamper != nil {
		tamper(claims)
	}
	if signer == nil {
		signer = f.key
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token": "access",
		"token_type":   "Bearer",
		"expires_in":   300,
		"id_token":     signToken(f.t, signer, claims),
	})
}

func writeTokenError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
}

func signToken(t *testing.T, key *rsa.PrivateKey, claims map[string]any) string {
	t.Helper()
	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: key, KeyID: fakeKeyID}},
		(&jose.SignerOptions{}).WithType("JWT"))
	require.NoError(t, err)
	payload, err := json.Marshal(claims)
	require.NoError(t, err)
	signed, err := signer.Sign(payload)
	require.NoError(t, err)
	raw, err := signed.CompactSerialize()
	require.NoError(t, err)
	return raw
}

func randomTestToken(t *testing.T) string {
	t.Helper()
	token, err := randomToken()
	require.NoError(t, err)
	return token
}

func (f *fakeIssuer) setTamper(tamper func(claims map[string]any)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tamper = tamper
}

func (f *fakeIssuer) config() OIDCConfig {
	return OIDCConfig{
		IssuerURL:    f.url(),
		ClientID:     fakeClientID,
		ClientSecret: fakeClientSecret,
		timeout:      2 * time.Second,
	}
}

func newTestOIDC(t *testing.T, cfg OIDCConfig, roles RoleMapping) *Authenticator {
	t.Helper()
	authenticator, err := NewAuthenticator(AcquisitionConfig{
		CallbackBaseURL: fakeGatewayBase,
		OIDC:            cfg,
		Roles:           roles,
	}, newTestRepositories(t).Users)
	require.NoError(t, err)
	return authenticator
}

// oidcDance runs begin, follows the redirect through the fake issuer as a
// browser would, and returns the callback request with its cookies.
func oidcDance(t *testing.T, authenticator *Authenticator) *http.Request {
	t.Helper()
	begin := httptest.NewRecorder()
	require.NoError(t, authenticator.Begin(begin,
		httptest.NewRequest(http.MethodGet, "/console/identity/oidc", nil), "oidc"))
	require.Equal(t, http.StatusTemporaryRedirect, begin.Code)

	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	response, err := client.Get(begin.Header().Get("Location"))
	require.NoError(t, err)
	_ = response.Body.Close()
	require.Equal(t, http.StatusFound, response.StatusCode)
	back, err := url.Parse(response.Header.Get("Location"))
	require.NoError(t, err)
	require.Equal(t, fakeGatewayBase+CallbackPath("oidc"), back.Scheme+"://"+back.Host+back.Path)

	callback := httptest.NewRequest(http.MethodGet, back.RequestURI(), nil)
	for _, cookie := range begin.Result().Cookies() {
		callback.AddCookie(cookie)
	}
	return callback
}

func completeOIDC(t *testing.T, authenticator *Authenticator) (Completion, error) {
	t.Helper()
	return authenticator.Complete(httptest.NewRecorder(), oidcDance(t, authenticator), "oidc")
}

func requireNoUsers(t *testing.T, authenticator *Authenticator) {
	t.Helper()
	listed, err := authenticator.users.List(context.Background(), 10, 0)
	require.NoError(t, err)
	require.Empty(t, listed)
}

// TestOIDCEndToEnd is the acceptance test for the OpenID Connect path: the
// code flow with PKCE, state, and nonce ends in a redeemed subject and one
// user record.
func TestOIDCEndToEnd(t *testing.T) {
	issuer := newFakeIssuer(t, map[string]any{
		"sub":            "user-42",
		"email":          "ada@example.com",
		"email_verified": true,
		"name":           "Ada Lovelace",
	})
	authenticator := newTestOIDC(t, issuer.config(), RoleMapping{})
	require.Equal(t, []string{"oidc"}, authenticator.Providers())

	completion, err := completeOIDC(t, authenticator)
	require.NoError(t, err)
	require.Equal(t, "oidc:user-42", completion.Subject)
	subject, err := authenticator.Authenticate(completion.Claim)
	require.NoError(t, err)
	require.Equal(t, "oidc:user-42", subject)

	record, err := authenticator.users.GetBySubject(context.Background(), subject)
	require.NoError(t, err)
	require.Equal(t, "ada@example.com", record.User.Email)
	require.Equal(t, "Ada Lovelace", record.User.DisplayName)
	require.Equal(t, RoleMember, record.User.EffectiveRole())

	issuer.mu.Lock()
	sent := issuer.lastAuthorize
	issuer.mu.Unlock()
	require.Equal(t, "code", sent.Get("response_type"))
	require.Equal(t, fakeClientID, sent.Get("client_id"))
	require.Equal(t, fakeGatewayBase+CallbackPath("oidc"), sent.Get("redirect_uri"))
	require.Equal(t, "openid email profile", sent.Get("scope"))
	require.Equal(t, "S256", sent.Get("code_challenge_method"))
	require.NotEmpty(t, sent.Get("nonce"))
	require.NotEmpty(t, sent.Get("state"))
}

// TestOIDCRefusesAnUntrustedIDToken holds each ID token check: a forged
// signature, another issuer, another audience, an expired token, and a
// replayed nonce never become a user.
func TestOIDCRefusesAnUntrustedIDToken(t *testing.T) {
	forger, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	cases := map[string]struct {
		tamper func(claims map[string]any)
		forge  bool
		reason string
	}{
		"bad signature":  {forge: true, reason: "signature"},
		"wrong issuer":   {tamper: func(c map[string]any) { c["iss"] = "https://issuer.invalid" }, reason: "issuer"},
		"wrong audience": {tamper: func(c map[string]any) { c["aud"] = "another-client" }, reason: "audience"},
		"expired token": {tamper: func(c map[string]any) {
			c["iat"] = time.Now().Add(-2 * time.Hour).Unix()
			c["exp"] = time.Now().Add(-time.Hour).Unix()
		}, reason: "expired"},
		"nonce mismatch": {tamper: func(c map[string]any) { c["nonce"] = "another-nonce" }, reason: "nonce"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			issuer := newFakeIssuer(t, map[string]any{"sub": "user-1", "email": "a@example.com"})
			issuer.setTamper(tc.tamper)
			if tc.forge {
				issuer.mu.Lock()
				issuer.signer = forger
				issuer.mu.Unlock()
			}
			authenticator := newTestOIDC(t, issuer.config(), RoleMapping{})

			_, err := completeOIDC(t, authenticator)
			require.Error(t, err)
			require.Contains(t, strings.ToLower(err.Error()), tc.reason)
			requireNoUsers(t, authenticator)
		})
	}
}

// TestOIDCRefusesAStateMismatch holds the CSRF guard: a callback whose state
// is not the one begin issued is refused before the code exchange.
func TestOIDCRefusesAStateMismatch(t *testing.T) {
	issuer := newFakeIssuer(t, map[string]any{"sub": "user-1"})
	authenticator := newTestOIDC(t, issuer.config(), RoleMapping{})

	callback := oidcDance(t, authenticator)
	query := callback.URL.Query()
	query.Set("state", "forged")
	callback.URL.RawQuery = query.Encode()
	_, err := authenticator.Complete(httptest.NewRecorder(), callback, "oidc")
	require.ErrorContains(t, err, "state does not match")
	require.Zero(t, issuer.tokenRequests.Load())
	requireNoUsers(t, authenticator)

	bare := httptest.NewRequest(http.MethodGet, CallbackPath("oidc")+"?state=s&code=c", nil)
	_, err = authenticator.Complete(httptest.NewRecorder(), bare, "oidc")
	require.ErrorContains(t, err, "no state cookie")
}

// TestOIDCUnverifiedEmailDoesNotMap holds the email rule: only boolean true
// in email_verified lets Starport store the email or match a role rule.
func TestOIDCUnverifiedEmailDoesNotMap(t *testing.T) {
	roles := RoleMapping{AdminEmails: []string{"ada@example.com"}}
	for name, verified := range map[string]any{
		"false":   false,
		"string":  "true",
		"missing": nil,
	} {
		t.Run(name, func(t *testing.T) {
			claims := map[string]any{"sub": "user-" + name, "email": "ada@example.com"}
			if verified != nil {
				claims["email_verified"] = verified
			}
			authenticator := newTestOIDC(t, newFakeIssuer(t, claims).config(), roles)
			completion, err := completeOIDC(t, authenticator)
			require.NoError(t, err)
			require.Nil(t, completion.RoleChange)
			record, err := authenticator.users.GetBySubject(context.Background(), completion.Subject)
			require.NoError(t, err)
			require.Equal(t, RoleMember, record.User.EffectiveRole())
			require.Empty(t, record.User.Email, "an unverified email is not stored")
		})
	}

	verified := map[string]any{"sub": "user-verified", "email": "Ada@Example.com", "email_verified": true}
	authenticator := newTestOIDC(t, newFakeIssuer(t, verified).config(), roles)
	completion, err := completeOIDC(t, authenticator)
	require.NoError(t, err)
	require.NotNil(t, completion.RoleChange)
	require.Equal(t, RoleAdmin, completion.RoleChange.To)
}

// TestOIDCGroupsMapToRoles holds the groups claim: an array or a single
// string under the configured claim name feeds the operator's role mapping.
func TestOIDCGroupsMapToRoles(t *testing.T) {
	roles := RoleMapping{AdminGroups: []string{"gateway-admins"}, AuditorGroups: []string{"security-review"}}

	admin := newFakeIssuer(t, map[string]any{
		"sub": "user-admin", "groups": []string{"engineering", "gateway-admins"},
	})
	authenticator := newTestOIDC(t, admin.config(), roles)
	completion, err := completeOIDC(t, authenticator)
	require.NoError(t, err)
	require.Equal(t, RoleAdmin, completion.RoleChange.To)

	auditor := newFakeIssuer(t, map[string]any{"sub": "user-auditor", "roles": "security-review"})
	cfg := auditor.config()
	cfg.GroupsClaim = "roles"
	authenticator = newTestOIDC(t, cfg, roles)
	completion, err = completeOIDC(t, authenticator)
	require.NoError(t, err)
	require.Equal(t, RoleAuditor, completion.RoleChange.To)

	// The default claim name is groups, so a groups claim under another
	// name does not match.
	elsewhere := newFakeIssuer(t, map[string]any{"sub": "user-other", "roles": []string{"gateway-admins"}})
	authenticator = newTestOIDC(t, elsewhere.config(), roles)
	completion, err = completeOIDC(t, authenticator)
	require.NoError(t, err)
	require.Nil(t, completion.RoleChange)
}

// TestOIDCGroupsClaimShapes pins which claim shapes give groups.
func TestOIDCGroupsClaimShapes(t *testing.T) {
	require.Equal(t, []string{"a", "b"}, groupsFrom([]any{"a", 7, "", "b"}))
	require.Equal(t, []string{"solo"}, groupsFrom("solo"))
	require.Nil(t, groupsFrom(""))
	require.Nil(t, groupsFrom(map[string]any{"a": true}))
	require.Nil(t, groupsFrom(nil))
}

// TestOIDCDiscoveryTimeoutDoesNotBlockStartup holds the availability rule:
// construction reaches no network, a hung issuer fails within the bound, the
// provider refuses while unavailable, and a later attempt recovers.
func TestOIDCDiscoveryTimeoutDoesNotBlockStartup(t *testing.T) {
	issuer := newFakeIssuer(t, map[string]any{"sub": "user-late"})
	var hung atomic.Bool
	var requests atomic.Int32
	hung.Store(true)
	release := make(chan struct{})
	healthy := issuer.server.Config.Handler
	issuer.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if hung.Load() {
			select {
			case <-release:
			case <-r.Context().Done():
			}
			return
		}
		healthy.ServeHTTP(w, r)
	})
	// Close waits for open handlers, so release them first.
	t.Cleanup(func() { close(release) })

	cfg := issuer.config()
	cfg.timeout = 200 * time.Millisecond
	authenticator := newTestOIDC(t, cfg, RoleMapping{})
	require.Zero(t, requests.Load(), "construction must not contact the issuer")
	require.Equal(t, []string{"oidc"}, authenticator.Providers())

	path := authenticator.paths["oidc"].(*oidcPath)
	clock := time.Now()
	path.now = func() time.Time { return clock }

	started := time.Now()
	failures := authenticator.Prepare(context.Background())
	require.Less(t, time.Since(started), 5*time.Second)
	require.ErrorIs(t, failures["oidc"], ErrIdentityProviderUnavailable)

	// A recent failure answers from memory, without another issuer request.
	attempts := requests.Load()
	err := authenticator.Begin(httptest.NewRecorder(),
		httptest.NewRequest(http.MethodGet, "/console/identity/oidc", nil), "oidc")
	require.ErrorIs(t, err, ErrIdentityProviderUnavailable)
	require.Equal(t, attempts, requests.Load())

	hung.Store(false)
	clock = clock.Add(oidcRetryInterval + time.Second)
	_, err = authenticator.Complete(httptest.NewRecorder(), oidcDance(t, authenticator), "oidc")
	require.NoError(t, err)
}

// TestOIDCClientSecretSource holds the reference path: the secret is read
// when the path becomes ready, and a failed read leaves it unavailable.
func TestOIDCClientSecretSource(t *testing.T) {
	issuer := newFakeIssuer(t, map[string]any{"sub": "user-ref"})
	cfg := issuer.config()
	cfg.ClientSecret = ""
	var reads atomic.Int32
	cfg.ClientSecretSource = func(context.Context) (string, error) {
		reads.Add(1)
		return fakeClientSecret, nil
	}
	authenticator := newTestOIDC(t, cfg, RoleMapping{})
	require.Zero(t, reads.Load())
	_, err := completeOIDC(t, authenticator)
	require.NoError(t, err)
	require.Equal(t, int32(1), reads.Load())

	cfg.ClientSecretSource = func(context.Context) (string, error) {
		return "", errors.New("store denied access")
	}
	authenticator = newTestOIDC(t, cfg, RoleMapping{})
	err = authenticator.Begin(httptest.NewRecorder(),
		httptest.NewRequest(http.MethodGet, "/console/identity/oidc", nil), "oidc")
	require.ErrorIs(t, err, ErrIdentityProviderUnavailable)
	require.ErrorContains(t, err, "store denied access")
}

// TestOIDCConfigValidation holds the startup refusals: each names what is
// wrong, and none contacts the issuer.
func TestOIDCConfigValidation(t *testing.T) {
	valid := OIDCConfig{IssuerURL: "https://issuer.example.com", ClientID: "c", ClientSecret: "s"}
	require.NoError(t, valid.validate())

	source := func(context.Context) (string, error) { return "s", nil }
	cases := map[string]struct {
		mutate func(*OIDCConfig)
		want   error
	}{
		"no issuer":      {func(c *OIDCConfig) { c.IssuerURL = "" }, ErrIncompleteOIDC},
		"no client":      {func(c *OIDCConfig) { c.ClientID = "" }, ErrIncompleteOIDC},
		"no secret":      {func(c *OIDCConfig) { c.ClientSecret = "" }, ErrIncompleteOIDC},
		"two secrets":    {func(c *OIDCConfig) { c.ClientSecretSource = source }, ErrOIDCSecretConflict},
		"plain http":     {func(c *OIDCConfig) { c.IssuerURL = "http://issuer.example.com" }, ErrInvalidOIDCIssuer},
		"relative":       {func(c *OIDCConfig) { c.IssuerURL = "issuer.example.com" }, ErrInvalidOIDCIssuer},
		"query":          {func(c *OIDCConfig) { c.IssuerURL = "https://issuer.example.com?x=1" }, ErrInvalidOIDCIssuer},
		"spaced scope":   {func(c *OIDCConfig) { c.ExtraScopes = []string{"groups offline"} }, ErrInvalidOIDCScope},
		"empty scope":    {func(c *OIDCConfig) { c.ExtraScopes = []string{""} }, ErrInvalidOIDCScope},
		"blank claim":    {func(c *OIDCConfig) { c.GroupsClaim = "  " }, ErrInvalidOIDCGroupsClaim},
		"long label":     {func(c *OIDCConfig) { c.DisplayName = strings.Repeat("x", 65) }, ErrInvalidOIDCDisplayName},
		"no secret, src": {func(c *OIDCConfig) { c.ClientSecret = ""; c.ClientSecretSource = source }, nil},
		"loopback http":  {func(c *OIDCConfig) { c.IssuerURL = "http://127.0.0.1:8080/realms/x" }, nil},
		"localhost http": {func(c *OIDCConfig) { c.IssuerURL = "http://localhost:8080" }, nil},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := valid
			tc.mutate(&cfg)
			err := AcquisitionConfig{CallbackBaseURL: fakeGatewayBase, OIDC: cfg}.Validate()
			if tc.want == nil {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, tc.want)
		})
	}

	require.Equal(t, []string{"openid", "email", "profile"}, valid.scopes())
	withGroups := valid
	withGroups.ExtraScopes = []string{"groups", "email", "offline_access"}
	require.Equal(t, []string{"openid", "email", "profile", "groups", "offline_access"}, withGroups.scopes())
}

// TestOIDCDisplayNameReachesTheLabels holds the console label: an operator's
// display name is reported by provider name, and no name reports nothing.
func TestOIDCDisplayNameReachesTheLabels(t *testing.T) {
	cfg := OIDCConfig{
		IssuerURL: "https://issuer.example.com", ClientID: "c", ClientSecret: "s",
		DisplayName: " Example SSO ",
	}
	require.Equal(t, map[string]string{"oidc": "Example SSO"}, newTestOIDC(t, cfg, RoleMapping{}).Labels())
	cfg.DisplayName = ""
	require.Empty(t, newTestOIDC(t, cfg, RoleMapping{}).Labels())
}

// TestOIDCDiscoveryOutlivesACanceledRequest holds the failure memory: a
// request that leaves early does not record a failure for the issuer.
func TestOIDCDiscoveryOutlivesACanceledRequest(t *testing.T) {
	issuer := newFakeIssuer(t, map[string]any{"sub": "user-early"})
	authenticator := newTestOIDC(t, issuer.config(), RoleMapping{})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	request := httptest.NewRequest(http.MethodGet, "/console/identity/oidc", nil).WithContext(ctx)
	require.NoError(t, authenticator.Begin(httptest.NewRecorder(), request, "oidc"))

	_, err := completeOIDC(t, authenticator)
	require.NoError(t, err)
}
