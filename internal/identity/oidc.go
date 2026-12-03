package identity

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// This file is the generic OpenID Connect acquisition path: the authorization
// code flow against any issuer that publishes a discovery document. It proves
// who a person is with a signed ID token. It hands the claims across the seam
// in authenticator.go, like the gothic and WorkOS paths.

// oidcProviderName is the one name this path serves. It is the segment in the
// identity routes and the prefix of every subject this path acquires.
const oidcProviderName = "oidc"

// oidcStateCookie carries the state, the nonce, and the PKCE verifier across
// the dance. The callback must return the state that begin issued.
const oidcStateCookie = "starport_oidc_state"

// defaultGroupsClaim is the ID token claim read for groups when the operator
// names no other claim.
const defaultGroupsClaim = "groups"

const (
	// defaultOIDCTimeout bounds discovery, the key fetch, and the code
	// exchange, so a slow issuer cannot hold a request or startup.
	defaultOIDCTimeout = 10 * time.Second
	// oidcRetryInterval is the minimum time between two discovery attempts
	// after a failure, so an unavailable issuer is not asked on every request.
	oidcRetryInterval = 30 * time.Second
	// maxDisplayNameLength bounds the operator's label for the console.
	maxDisplayNameLength = 64
)

var (
	// ErrIncompleteOIDC reports an OpenID Connect config without its issuer,
	// client ID, or client secret.
	ErrIncompleteOIDC = errors.New("OpenID Connect needs an issuer URL, a client ID, and a client secret")
	// ErrOIDCSecretConflict reports a config that sets both a client secret
	// and a client secret source.
	ErrOIDCSecretConflict = errors.New("OpenID Connect takes a client secret or a client secret reference, not both")
	// ErrInvalidOIDCIssuer reports an issuer that is not an https URL, or an
	// http URL on a loopback host.
	ErrInvalidOIDCIssuer = errors.New(
		"OpenID Connect issuer URL must be an absolute https URL with no query or fragment (http is allowed only on a loopback host)")
	// ErrInvalidOIDCScope reports an empty scope or a scope with a space.
	ErrInvalidOIDCScope = errors.New("OpenID Connect scopes must be nonempty and contain no spaces")
	// ErrInvalidOIDCGroupsClaim reports an empty groups claim name.
	ErrInvalidOIDCGroupsClaim = errors.New("OpenID Connect groups claim name must not be empty")
	// ErrInvalidOIDCDisplayName reports a display name longer than the console
	// can show.
	ErrInvalidOIDCDisplayName = errors.New("OpenID Connect display name must be 64 characters or fewer")
	// ErrIdentityProviderUnavailable reports an identity provider that this
	// gateway could not reach. The path tries again on a later request.
	ErrIdentityProviderUnavailable = errors.New("identity provider is unavailable")
)

// OIDCConfig is what an operator supplies to open the OpenID Connect path.
// The issuer publishes the discovery document at
// <issuer>/.well-known/openid-configuration.
type OIDCConfig struct {
	// IssuerURL must match the issuer in the discovery document exactly.
	IssuerURL string
	ClientID  string
	// ClientSecret is the static secret. Set it or ClientSecretSource.
	ClientSecret string
	// ClientSecretSource reads the secret from a store when the path first
	// becomes ready. The composition root binds it.
	ClientSecretSource func(context.Context) (string, error)
	// ExtraScopes are requested after openid, email, and profile.
	ExtraScopes []string
	// GroupsClaim names the ID token claim that holds the person's groups.
	// Empty means "groups".
	GroupsClaim string
	// DisplayName is the label the console shows. Empty leaves the default.
	DisplayName string

	// timeout overrides defaultOIDCTimeout. Tests shorten it.
	timeout time.Duration
}

// configured reports whether the operator supplied any of this at all.
func (c OIDCConfig) configured() bool {
	return c.IssuerURL != "" || c.ClientID != "" || c.ClientSecret != "" ||
		c.ClientSecretSource != nil || len(c.ExtraScopes) > 0 || c.DisplayName != ""
}

// validate checks the settings without reaching the issuer.
func (c OIDCConfig) validate() error {
	if strings.TrimSpace(c.IssuerURL) == "" || strings.TrimSpace(c.ClientID) == "" ||
		(c.ClientSecret == "" && c.ClientSecretSource == nil) {
		return ErrIncompleteOIDC
	}
	if c.ClientSecret != "" && c.ClientSecretSource != nil {
		return ErrOIDCSecretConflict
	}
	if err := validateIssuer(c.IssuerURL); err != nil {
		return err
	}
	for _, scope := range c.ExtraScopes {
		if scope == "" || strings.ContainsAny(scope, " \t\r\n") {
			return fmt.Errorf("%w: %q", ErrInvalidOIDCScope, scope)
		}
	}
	if c.GroupsClaim != "" && strings.TrimSpace(c.GroupsClaim) == "" {
		return ErrInvalidOIDCGroupsClaim
	}
	if len([]rune(c.DisplayName)) > maxDisplayNameLength {
		return ErrInvalidOIDCDisplayName
	}
	return nil
}

// validateIssuer accepts https, and http only on a loopback host, where no
// network carries the token.
func validateIssuer(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.RawQuery != "" || parsed.Fragment != "" ||
		parsed.User != nil {
		return fmt.Errorf("%w: %q", ErrInvalidOIDCIssuer, raw)
	}
	switch parsed.Scheme {
	case "https":
		return nil
	case "http":
		if isLoopbackHost(parsed.Hostname()) {
			return nil
		}
	}
	return fmt.Errorf("%w: %q", ErrInvalidOIDCIssuer, raw)
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// scopes returns openid, email, and profile, then the extra scopes without repeats.
func (c OIDCConfig) scopes() []string {
	scopes := []string{oidc.ScopeOpenID, oidc.ScopeEmail, oidc.ScopeProfile}
	for _, scope := range c.ExtraScopes {
		if !slices.Contains(scopes, scope) {
			scopes = append(scopes, scope)
		}
	}
	return scopes
}

// oidcPath is the OpenID Connect acquisition path. Construction reaches no
// network; discovery happens when the path first becomes ready.
type oidcPath struct {
	cfg         OIDCConfig
	redirectURI string
	groupsClaim string
	timeout     time.Duration
	client      *http.Client
	// secure mirrors the callback base's scheme, as the WorkOS path does.
	secure bool
	// now is injected for tests. A nil value means time.Now.
	now func() time.Time

	mu          sync.Mutex
	discovered  *oidcSession
	lastAttempt time.Time
	lastErr     error
}

// oidcSession is what discovery produced: the OAuth endpoints with the
// resolved client secret, and the verifier bound to the issuer's keys.
type oidcSession struct {
	oauth    oauth2.Config
	verifier *oidc.IDTokenVerifier
}

// newOIDCPath validates the operator's settings and builds the path. It does
// not contact the issuer.
func newOIDCPath(base string, cfg OIDCConfig) (*oidcPath, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	timeout := cfg.timeout
	if timeout <= 0 {
		timeout = defaultOIDCTimeout
	}
	groupsClaim := strings.TrimSpace(cfg.GroupsClaim)
	if groupsClaim == "" {
		groupsClaim = defaultGroupsClaim
	}
	return &oidcPath{
		cfg:         cfg,
		redirectURI: base + CallbackPath(oidcProviderName),
		groupsClaim: groupsClaim,
		timeout:     timeout,
		client:      &http.Client{Timeout: timeout},
		secure:      strings.HasPrefix(base, "https://"),
	}, nil
}

// prepare makes the path ready ahead of the first request. Startup calls it
// in the background, so a slow or absent issuer delays nothing.
func (p *oidcPath) prepare(ctx context.Context) error {
	_, err := p.ready(ctx)
	return err
}

// ready returns the discovered session, discovering it when no attempt is
// recent. A failure is kept for oidcRetryInterval and answered from memory.
func (p *oidcPath) ready(ctx context.Context) (*oidcSession, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.discovered != nil {
		return p.discovered, nil
	}
	now := p.clock()
	if !p.lastAttempt.IsZero() && now.Sub(p.lastAttempt) < oidcRetryInterval {
		return nil, fmt.Errorf("%w: %s: %w", ErrIdentityProviderUnavailable, oidcProviderName, p.lastErr)
	}
	p.lastAttempt = now
	session, err := p.discover(ctx)
	if err != nil {
		p.lastErr = err
		return nil, fmt.Errorf("%w: %s: %w", ErrIdentityProviderUnavailable, oidcProviderName, err)
	}
	p.discovered = session
	return session, nil
}

// discover reads the client secret and the issuer's discovery document
// within one bounded attempt. A request that leaves early does not cancel it,
// so a closed browser tab does not count as an issuer failure.
func (p *oidcPath) discover(ctx context.Context) (*oidcSession, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), p.timeout)
	defer cancel()
	secret := p.cfg.ClientSecret
	if p.cfg.ClientSecretSource != nil {
		resolved, err := p.cfg.ClientSecretSource(ctx)
		if err != nil {
			return nil, fmt.Errorf("read the client secret: %w", err)
		}
		if resolved == "" {
			return nil, errors.New("read the client secret: the reference holds no value")
		}
		secret = resolved
	}
	// The key set keeps the client from this context and ignores its cancel,
	// so later key fetches still work after discovery returns.
	provider, err := oidc.NewProvider(oidc.ClientContext(ctx, p.client), p.cfg.IssuerURL)
	if err != nil {
		return nil, fmt.Errorf("discover %s: %w", p.cfg.IssuerURL, err)
	}
	return &oidcSession{
		oauth: oauth2.Config{
			ClientID:     p.cfg.ClientID,
			ClientSecret: secret,
			Endpoint:     provider.Endpoint(),
			RedirectURL:  p.redirectURI,
			Scopes:       p.cfg.scopes(),
		},
		verifier: provider.Verifier(&oidc.Config{ClientID: p.cfg.ClientID, Now: p.now}),
	}, nil
}

// begin sends the browser to the issuer's authorization endpoint with a
// fresh state, nonce, and PKCE challenge.
func (p *oidcPath) begin(w http.ResponseWriter, r *http.Request, _ string) error {
	session, err := p.ready(r.Context())
	if err != nil {
		return err
	}
	state, err := randomToken()
	if err != nil {
		return fmt.Errorf("issue OpenID Connect state: %w", err)
	}
	nonce, err := randomToken()
	if err != nil {
		return fmt.Errorf("issue OpenID Connect nonce: %w", err)
	}
	verifier := oauth2.GenerateVerifier()
	// #nosec G124 -- Secure mirrors the operator's callback scheme, as the
	// WorkOS path does: a local http deployment needs a plain cookie.
	http.SetCookie(w, &http.Cookie{
		Name:     oidcStateCookie,
		Value:    state + "." + nonce + "." + verifier,
		Path:     "/console/identity/" + oidcProviderName,
		MaxAge:   int(claimTTL.Seconds() * 10),
		Secure:   p.secure,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	destination := session.oauth.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier))
	// #nosec G710 -- The destination is the issuer's authorization endpoint
	// from its discovery document; nothing in the request chooses it.
	http.Redirect(w, r, destination, http.StatusTemporaryRedirect)
	return nil
}

// complete finishes the callback: it checks the state, exchanges the code
// with the PKCE verifier, verifies the ID token, and checks the nonce.
func (p *oidcPath) complete(
	w http.ResponseWriter, r *http.Request, _ string,
) (acquiredIdentity, error) {
	cookie, err := r.Cookie(oidcStateCookie)
	if err != nil || cookie.Value == "" {
		return acquiredIdentity{}, errors.New("OpenID Connect callback carries no state cookie")
	}
	// The state is single-use, so the cookie expires whatever happens next.
	// #nosec G124 -- the rule reads the attributes of a cookie being expired.
	http.SetCookie(w, &http.Cookie{
		Name:     oidcStateCookie,
		Path:     "/console/identity/" + oidcProviderName,
		MaxAge:   -1,
		Secure:   p.secure,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	parts := strings.Split(cookie.Value, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return acquiredIdentity{}, errors.New("OpenID Connect state cookie is malformed")
	}
	expectedState, expectedNonce, verifier := parts[0], parts[1], parts[2]
	query := r.URL.Query()
	if subtle.ConstantTimeCompare([]byte(query.Get("state")), []byte(expectedState)) != 1 {
		return acquiredIdentity{}, errors.New("OpenID Connect callback state does not match the one begin issued")
	}
	if code := query.Get("error"); code != "" {
		return acquiredIdentity{}, fmt.Errorf("OpenID Connect issuer refused the request: %.64s", code)
	}
	code := query.Get("code")
	if code == "" {
		return acquiredIdentity{}, errors.New("OpenID Connect callback carries no code")
	}
	session, err := p.ready(r.Context())
	if err != nil {
		return acquiredIdentity{}, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), p.timeout)
	defer cancel()
	ctx = context.WithValue(ctx, oauth2.HTTPClient, p.client)
	token, err := session.oauth.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return acquiredIdentity{}, fmt.Errorf("exchange OpenID Connect code: %w", err)
	}
	rawIDToken, _ := token.Extra("id_token").(string)
	if rawIDToken == "" {
		return acquiredIdentity{}, errors.New("OpenID Connect token response carries no ID token")
	}
	idToken, err := session.verifier.Verify(oidc.ClientContext(ctx, p.client), rawIDToken)
	if err != nil {
		return acquiredIdentity{}, fmt.Errorf("verify OpenID Connect ID token: %w", err)
	}
	// go-oidc does not check the nonce, so this path does.
	if subtle.ConstantTimeCompare([]byte(idToken.Nonce), []byte(expectedNonce)) != 1 {
		return acquiredIdentity{}, errors.New("OpenID Connect ID token nonce does not match the one begin issued")
	}
	return p.identityFrom(idToken)
}

// identityFrom reads the person from a verified ID token. It takes the email
// only when the token states email_verified as boolean true.
func (p *oidcPath) identityFrom(idToken *oidc.IDToken) (acquiredIdentity, error) {
	var claims map[string]any
	if err := idToken.Claims(&claims); err != nil {
		return acquiredIdentity{}, fmt.Errorf("read OpenID Connect claims: %w", err)
	}
	email, _ := claims["email"].(string)
	verified, _ := claims["email_verified"].(bool)
	if !verified {
		email = ""
	}
	name, _ := claims["name"].(string)
	if strings.TrimSpace(name) == "" {
		name, _ = claims["preferred_username"].(string)
	}
	return acquiredIdentity{
		id:            idToken.Subject,
		email:         email,
		displayName:   strings.TrimSpace(name),
		emailVerified: verified && strings.TrimSpace(email) != "",
		groups:        groupsFrom(claims[p.groupsClaim]),
	}, nil
}

// groupsFrom reads a groups claim that is an array of strings or one string.
// Any other shape, and any entry that is not a string, gives no group.
func groupsFrom(value any) []string {
	switch typed := value.(type) {
	case string:
		if typed == "" {
			return nil
		}
		return []string{typed}
	case []any:
		groups := make([]string, 0, len(typed))
		for _, entry := range typed {
			if group, ok := entry.(string); ok && group != "" {
				groups = append(groups, group)
			}
		}
		return groups
	default:
		return nil
	}
}

func (p *oidcPath) clock() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}

// randomToken returns 32 random bytes, base64url-encoded without padding.
func randomToken() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}
