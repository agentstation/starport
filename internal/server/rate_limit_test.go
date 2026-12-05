package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentstation/starport/internal/apikey"
	"github.com/agentstation/starport/internal/limits"
	"github.com/agentstation/starport/internal/localauth"
	"github.com/agentstation/starport/internal/ratelimit"
	"github.com/agentstation/starport/internal/server/requestctx"
	"github.com/agentstation/starport/internal/storage"
)

func TestRateLimitMiddlewareEnforcesLimitPerAPIKeyID(t *testing.T) {
	store := storage.NewMockStore()
	rateLimits, err := ratelimit.Open(store, nil)
	require.NoError(t, err)
	server := &Server{
		cfg: &Config{
			EnableRateLimiting:         true,
			RateLimitRequestsPerWindow: 1,
			RateLimitWindow:            time.Minute,
		},
		rateLimits: rateLimits,
	}

	handler := server.rateLimit(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	first := httptest.NewRecorder()
	handler.ServeHTTP(first, authenticatedRateLimitRequest("STARPORT_key_one"))

	require.Equal(t, http.StatusOK, first.Code)
	assert.Equal(t, "1", first.Header().Get("X-RateLimit-Limit"))
	assert.Equal(t, "0", first.Header().Get("X-RateLimit-Remaining"))
	assert.NotEmpty(t, first.Header().Get("X-RateLimit-Reset"))

	second := httptest.NewRecorder()
	handler.ServeHTTP(second, authenticatedRateLimitRequest("STARPORT_key_one"))

	require.Equal(t, http.StatusTooManyRequests, second.Code)
	assert.Equal(t, "1", second.Header().Get("X-RateLimit-Limit"))
	assert.Equal(t, "0", second.Header().Get("X-RateLimit-Remaining"))
	assert.NotEmpty(t, second.Header().Get("Retry-After"))
	assert.Contains(t, second.Body.String(), "Rate limit exceeded")

	otherKey := httptest.NewRecorder()
	handler.ServeHTTP(otherKey, authenticatedRateLimitRequest("STARPORT_key_two"))

	require.Equal(t, http.StatusOK, otherKey.Code)
	assert.Equal(t, "0", otherKey.Header().Get("X-RateLimit-Remaining"))
}

func TestRateLimitMiddlewareDisabledByDefault(t *testing.T) {
	server := &Server{
		cfg: &Config{},
	}

	called := false
	handler := server.rateLimit(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusAccepted)
	}))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/test", nil))

	require.Equal(t, http.StatusAccepted, rec.Code)
	assert.True(t, called)
}

func TestRateLimitMiddlewareRequiresAuthenticatedCaller(t *testing.T) {
	server := &Server{
		cfg: &Config{
			EnableRateLimiting:         true,
			RateLimitRequestsPerWindow: 1,
			RateLimitWindow:            time.Minute,
		},
		rateLimits: mustOpenRateLimitRepository(t),
	}

	handler := server.rateLimit(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/test", nil))

	require.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.Contains(t, rec.Body.String(), "Rate limit caller missing")
}

func TestPerKeyRequestLimitOverridesGlobal(t *testing.T) {
	server := &Server{
		cfg: &Config{
			EnableRateLimiting:         true,
			RateLimitRequestsPerWindow: 100,
			RateLimitWindow:            time.Minute,
		},
		rateLimits: mustOpenRateLimitRepository(t),
	}

	handler := server.rateLimit(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	limited := &apikey.APIKey{
		ID:     "key-limited",
		Name:   "limited",
		Scopes: []string{"*"},
		Active: true,
		Limits: &limits.Limits{
			Requests: &limits.RequestLimit{Limit: 1, WindowSeconds: 60},
		},
	}

	first := httptest.NewRecorder()
	handler.ServeHTTP(first, rateLimitRequestWithModel(limited))
	require.Equal(t, http.StatusOK, first.Code)
	assert.Equal(t, "1", first.Header().Get("X-RateLimit-Limit"),
		"per-key limit must beat the global window")

	second := httptest.NewRecorder()
	handler.ServeHTTP(second, rateLimitRequestWithModel(limited))
	require.Equal(t, http.StatusTooManyRequests, second.Code)

	// A key without an override still uses the global window.
	unlimited := &apikey.APIKey{ID: "key-global", Name: "global", Scopes: []string{"*"}, Active: true}
	global := httptest.NewRecorder()
	handler.ServeHTTP(global, rateLimitRequestWithModel(unlimited))
	require.Equal(t, http.StatusOK, global.Code)
	assert.Equal(t, "100", global.Header().Get("X-RateLimit-Limit"))
}

func TestPerKeyRequestLimitAppliesWhenGlobalDisabled(t *testing.T) {
	server := &Server{
		cfg:        &Config{},
		rateLimits: mustOpenRateLimitRepository(t),
	}

	handler := server.rateLimit(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	limited := &apikey.APIKey{
		ID:     "key-explicit",
		Name:   "explicit",
		Scopes: []string{"*"},
		Active: true,
		Limits: &limits.Limits{
			Requests: &limits.RequestLimit{Limit: 1, WindowSeconds: 60},
		},
	}

	first := httptest.NewRecorder()
	handler.ServeHTTP(first, rateLimitRequestWithModel(limited))
	require.Equal(t, http.StatusOK, first.Code)

	second := httptest.NewRecorder()
	handler.ServeHTTP(second, rateLimitRequestWithModel(limited))
	require.Equal(t, http.StatusTooManyRequests, second.Code,
		"an explicit per-key limit is admin intent and applies without the global default")
}

func rateLimitRequestWithModel(apiKey *apikey.APIKey) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	ctx := requestctx.WithAPIKeyID(req.Context(), apiKey.ID)
	ctx = requestctx.WithAPIKeyModel(ctx, apiKey)
	return req.WithContext(ctx)
}

func mustOpenRateLimitRepository(t *testing.T) ratelimit.Repository {
	t.Helper()
	repository, err := ratelimit.Open(storage.NewMockStore(), nil)
	require.NoError(t, err)
	return repository
}

func authenticatedRateLimitRequest(keyID string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	ctx := context.WithValue(req.Context(), ContextKeyAPIKeyID, keyID)
	return req.WithContext(ctx)
}

// failingRateLimits refuses each consumption, as a fenced counter write does
// after a Valkey primary promotion.
type failingRateLimits struct{ err error }

func (f failingRateLimits) Consume(context.Context, string, int64, time.Duration) (ratelimit.Decision, error) {
	return ratelimit.Decision{}, f.err
}

func TestRateLimitStoreErrorAnswersWithdrawnAdmission(t *testing.T) {
	for name, tc := range map[string]struct {
		withdrawn error
		status    int
		message   string
	}{
		"admission-retained":  {status: http.StatusInternalServerError, message: "Rate limit error"},
		"admission-withdrawn": {withdrawn: errors.New("recovery approval closed"), status: http.StatusServiceUnavailable, message: "Authorization is temporarily unavailable"},
	} {
		t.Run(name, func(t *testing.T) {
			auth := &AuthMiddleware{recoveryAdmission: func() error { return tc.withdrawn }}
			server := &Server{
				cfg:        &Config{EnableRateLimiting: true, RateLimitRequestsPerWindow: 1, RateLimitWindow: time.Minute},
				rateLimits: failingRateLimits{err: storage.ErrIncarnationChanged},
				auth:       auth,
			}
			called := false
			handler := server.rateLimit(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				called = true
				w.WriteHeader(http.StatusOK)
			}))
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, authenticatedRateLimitRequest("STARPORT_key_one"))
			require.False(t, called, "a refused counter write never admits the request")
			require.Equal(t, tc.status, recorder.Code)
			require.Contains(t, recorder.Body.String(), tc.message)
			if tc.withdrawn != nil {
				require.Equal(t, "1", recorder.Header().Get("Retry-After"))
			}
		})
	}
}

// TestSCIMRequestLimitStoreErrorAnswersWithdrawnAdmission proves that the SCIM
// meter answers a fenced counter write as the /v1 meter does: 503 with a
// retry once recovery withdrew admission, and 500 for any other store error.
func TestSCIMRequestLimitStoreErrorAnswersWithdrawnAdmission(t *testing.T) {
	for name, tc := range map[string]struct {
		withdrawn error
		status    int
	}{
		"admission-retained":  {status: http.StatusInternalServerError},
		"admission-withdrawn": {withdrawn: errors.New("recovery approval closed"), status: http.StatusServiceUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			server := &Server{
				cfg:        &Config{SCIMRequestsPerMinute: 2},
				rateLimits: failingRateLimits{err: storage.ErrIncarnationChanged},
				auth:       &AuthMiddleware{recoveryAdmission: func() error { return tc.withdrawn }},
			}
			called := false
			handler := server.scimRateLimit(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				called = true
				w.WriteHeader(http.StatusOK)
			}))
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, authenticatedRateLimitRequest("STARPORT_key_one"))
			require.False(t, called, "a refused counter write never admits the request")
			require.Equal(t, tc.status, recorder.Code)
			require.Contains(t, recorder.Body.String(), "urn:ietf:params:scim:api:messages:2.0:Error")
			if tc.withdrawn != nil {
				require.Equal(t, "1", recorder.Header().Get("Retry-After"))
			}
		})
	}
}

// consoleRateLimitHarness is the authentication middleware in front of the
// rate limiter, with the deployment default at the shipped 60 requests a
// minute. A request through it authenticates the way the console does: with a
// session cookie and no gateway key.
func consoleRateLimitHarness(t *testing.T) (http.Handler, localauth.Token) {
	t.Helper()
	token := sessionToken(t, 1)
	middleware := sessionHarness(t, localauth.NewGate(token, "127.0.0.1"))
	server := &Server{
		cfg: &Config{
			EnableRateLimiting:         true,
			RateLimitRequestsPerWindow: 60,
			RateLimitWindow:            time.Minute,
		},
		rateLimits: mustOpenRateLimitRepository(t),
	}
	handler := middleware.RequireAPIKey(server.rateLimit(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))
	return handler, token
}

func consoleSessionRequest(cookie string) *http.Request {
	request := httptest.NewRequest(http.MethodGet, "/api/v1/admin/keys", nil)
	request.AddCookie(&http.Cookie{Name: localauth.SessionCookie, Value: cookie})
	return request
}

// TestAConsoleSessionIsNotRefusedAtTheKeyDefault covers the console reading
// the gateway at the pace a person clicks through it. One page load reads
// several admin resources, so 200 reads in a minute is ordinary use. The
// deployment default for a key (60 a minute) refused that session from its
// sixty-first read on.
func TestAConsoleSessionIsNotRefusedAtTheKeyDefault(t *testing.T) {
	handler, token := consoleRateLimitHarness(t)
	cookie := openSession(t, token)
	for i := range 200 {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, consoleSessionRequest(cookie))
		require.Equal(t, http.StatusOK, recorder.Code, "console read %d was refused: %s", i+1, recorder.Body.String())
	}
}

// TestAConsoleSessionHasItsOwnMeter proves the console meter is a bound, not
// an exemption, and that its refusal names it. The session meter allows 600 a
// minute at the default, and the 601st read is refused as a console session
// refusal, not as a key refusal.
func TestAConsoleSessionHasItsOwnMeter(t *testing.T) {
	handler, token := consoleRateLimitHarness(t)
	cookie := openSession(t, token)
	for i := range consoleSessionRequestsPerMinute {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, consoleSessionRequest(cookie))
		require.Equal(t, http.StatusOK, recorder.Code, "console read %d", i+1)
		if i == 0 {
			assert.Equal(t, "600", recorder.Header().Get("X-RateLimit-Limit"))
		}
	}
	refused := httptest.NewRecorder()
	handler.ServeHTTP(refused, consoleSessionRequest(cookie))
	require.Equal(t, http.StatusTooManyRequests, refused.Code)
	assert.Contains(t, refused.Body.String(), "Rate limit exceeded: console session request limit")
	assert.NotEmpty(t, refused.Header().Get("Retry-After"))
}

// TestARateLimitRefusalNamesTheMeterThatRefused covers the message for each
// meter. A key on the deployment default was told "key request limit", which
// reads as a limit set on the key, and a console session got the same words
// though it holds no key.
func TestARateLimitRefusalNamesTheMeterThatRefused(t *testing.T) {
	server := &Server{
		cfg: &Config{
			EnableRateLimiting:         true,
			RateLimitRequestsPerWindow: 1,
			RateLimitWindow:            time.Minute,
		},
		rateLimits: mustOpenRateLimitRepository(t),
	}
	handler := server.rateLimit(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	refusal := func(request func() *http.Request) string {
		t.Helper()
		first := httptest.NewRecorder()
		handler.ServeHTTP(first, request())
		require.Equal(t, http.StatusOK, first.Code)
		second := httptest.NewRecorder()
		handler.ServeHTTP(second, request())
		require.Equal(t, http.StatusTooManyRequests, second.Code)
		return second.Body.String()
	}

	defaulted := &apikey.APIKey{ID: "key-defaulted", Name: "defaulted", Scopes: []string{"*"}, Active: true}
	assert.Contains(t, refusal(func() *http.Request { return rateLimitRequestWithModel(defaulted) }),
		"Rate limit exceeded: deployment default key request limit")

	own := &apikey.APIKey{
		ID: "key-own", Name: "own", Scopes: []string{"*"}, Active: true,
		Limits: &limits.Limits{Requests: &limits.RequestLimit{Limit: 1, WindowSeconds: 60}},
	}
	assert.Contains(t, refusal(func() *http.Request { return rateLimitRequestWithModel(own) }),
		"Rate limit exceeded: key request limit")

	// A session on a key with its own limit is held to that limit: the
	// console meter replaces only the deployment default.
	session := &apikey.APIKey{
		ID: "key-session-own", Name: "session-own", Scopes: []string{"*"}, Active: true,
		Limits: &limits.Limits{Requests: &limits.RequestLimit{Limit: 1, WindowSeconds: 60}},
	}
	assert.Contains(t, refusal(func() *http.Request {
		request := rateLimitRequestWithModel(session)
		return request.WithContext(requestctx.WithConsoleSession(request.Context(), "ticket", ""))
	}), "Rate limit exceeded: key request limit")
}

func TestConsoleSessionRequestLimitScalesWithTheDefault(t *testing.T) {
	for name, tc := range map[string]struct {
		deployment limits.RequestLimit
		want       limits.RequestLimit
	}{
		"shipped default":   {limits.RequestLimit{Limit: 60, WindowSeconds: 60}, limits.RequestLimit{Limit: 600, WindowSeconds: 60}},
		"generous default":  {limits.RequestLimit{Limit: 1000, WindowSeconds: 60}, limits.RequestLimit{Limit: 10000, WindowSeconds: 60}},
		"tight default":     {limits.RequestLimit{Limit: 5, WindowSeconds: 60}, limits.RequestLimit{Limit: 600, WindowSeconds: 60}},
		"hour window floor": {limits.RequestLimit{Limit: 100, WindowSeconds: 3600}, limits.RequestLimit{Limit: 36000, WindowSeconds: 3600}},
		"short window":      {limits.RequestLimit{Limit: 1, WindowSeconds: 1}, limits.RequestLimit{Limit: 10, WindowSeconds: 1}},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, *consoleSessionRequestLimit(tc.deployment))
		})
	}
}
