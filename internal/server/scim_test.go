package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"

	"github.com/agentstation/starport/internal/account"
	"github.com/agentstation/starport/internal/apikey"
	"github.com/agentstation/starport/internal/audit"
	"github.com/agentstation/starport/internal/authmode"
	"github.com/agentstation/starport/internal/authorization"
	"github.com/agentstation/starport/internal/identity"
	"github.com/agentstation/starport/internal/inference"
	"github.com/agentstation/starport/internal/localauth"
	"github.com/agentstation/starport/internal/protocol/scim"
	"github.com/agentstation/starport/internal/server/controllers"
	"github.com/agentstation/starport/internal/storage"
)

// scimFixture is a test server with identity, SCIM, an admin key, and one
// SCIM token that the admin rotation endpoint issued.
type scimFixture struct {
	server  *Server
	people  identity.Repositories
	trail   *audit.Repository
	admin   string
	token   string
	tokenID string
}

func newSCIMFixture(t *testing.T, config *Config) scimFixture {
	t.Helper()
	var fixture scimFixture
	fixture.server = newTestServer(t, config, withTestDirectory(testDirectory{
		roles: identity.RoleMapping{AdminGroups: []string{"starport-admins"}},
		opened: func(people identity.Repositories, trail *audit.Repository) {
			fixture.people, fixture.trail = people, trail
		},
	}))
	fixture.admin = createServerAPIKey(t, fixture.server, "admin", []string{apikey.ScopeAdmin})
	fixture.token, fixture.tokenID = fixture.rotate(t)
	return fixture
}

func scimTestConfig() *Config {
	return &Config{Port: 7827, Host: "127.0.0.1", MaxRequestSize: 1 << 20}
}

// rotate issues a SCIM token through the admin endpoint and returns its
// secret and ID.
func (f scimFixture) rotate(t *testing.T) (string, string) {
	t.Helper()
	response := serveSCIM(f.server.Router(), http.MethodPost, "/api/v1/admin/scim/token", f.admin, "")
	require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
	var issued struct {
		Token struct {
			ID string `json:"id"`
		} `json:"token"`
		Secret  string `json:"secret"`
		BaseURL string `json:"base_url"`
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &issued))
	require.NotEmpty(t, issued.Secret)
	require.Equal(t, testSCIMBaseURL, issued.BaseURL)
	return issued.Secret, issued.Token.ID
}

func (f scimFixture) do(method, path, body string, header ...string) *httptest.ResponseRecorder {
	return serveSCIM(f.server.Router(), method, path, f.token, body, header...)
}

// serveSCIM sends one request with a bearer secret. Header holds name and
// value pairs.
func serveSCIM(router http.Handler, method, path, secret, body string, header ...string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	if secret != "" {
		request.Header.Set("Authorization", "Bearer "+secret)
	}
	if body != "" {
		request.Header.Set("Content-Type", scim.ContentType)
	}
	for i := 0; i+1 < len(header); i += 2 {
		request.Header.Set(header[i], header[i+1])
	}
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	return response
}

// requireSCIMError checks the RFC 7644 error message and its content type.
func requireSCIMError(t *testing.T, response *httptest.ResponseRecorder, status int, scimType string) {
	t.Helper()
	require.Equal(t, status, response.Code, response.Body.String())
	require.Equal(t, scim.ContentType, response.Header().Get("Content-Type"))
	var problem struct {
		Schemas  []string `json:"schemas"`
		Status   string   `json:"status"`
		SCIMType string   `json:"scimType"`
		Detail   string   `json:"detail"`
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &problem))
	require.Equal(t, []string{"urn:ietf:params:scim:api:messages:2.0:Error"}, problem.Schemas)
	require.Equal(t, strconv.Itoa(status), problem.Status)
	require.Equal(t, scimType, problem.SCIMType)
	require.NotEmpty(t, problem.Detail)
}

func decodeSCIMBody[T any](t *testing.T, response *httptest.ResponseRecorder, status int) T {
	t.Helper()
	require.Equal(t, status, response.Code, response.Body.String())
	require.Equal(t, scim.ContentType, response.Header().Get("Content-Type"))
	var value T
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &value))
	return value
}

func TestSCIMDiscoveryAndErrorFormat(t *testing.T) {
	fixture := newSCIMFixture(t, scimTestConfig())
	config := decodeSCIMBody[scim.ServiceProviderConfigDocument](t, fixture.do(http.MethodGet, "/scim/v2/ServiceProviderConfig", ""), http.StatusOK)
	require.True(t, config.Patch.Supported)
	require.Equal(t, testSCIMBaseURL+"/ServiceProviderConfig", config.Meta.Location)
	types := decodeSCIMBody[scim.ListResponse](t, fixture.do(http.MethodGet, "/scim/v2/ResourceTypes", ""), http.StatusOK)
	require.Equal(t, 2, types.TotalResults)
	decodeSCIMBody[scim.ResourceTypeDocument](t, fixture.do(http.MethodGet, "/scim/v2/ResourceTypes/User", ""), http.StatusOK)
	schemas := decodeSCIMBody[scim.ListResponse](t, fixture.do(http.MethodGet, "/scim/v2/Schemas", ""), http.StatusOK)
	require.Equal(t, 2, schemas.TotalResults)
	decodeSCIMBody[scim.SchemaDocument](t, fixture.do(http.MethodGet, "/scim/v2/Schemas/"+scim.SchemaGroup, ""), http.StatusOK)

	requireSCIMError(t, fixture.do(http.MethodGet, "/scim/v2/Schemas/unknown", ""), http.StatusNotFound, "")
	requireSCIMError(t, fixture.do(http.MethodGet, "/scim/v2/Bulk", ""), http.StatusNotFound, "")
	requireSCIMError(t, fixture.do(http.MethodPost, "/scim/v2/ServiceProviderConfig", "{}"), http.StatusMethodNotAllowed, "")
	requireSCIMError(t, fixture.do(http.MethodGet, `/scim/v2/Users?filter=userName+co+"ada"`, ""), http.StatusBadRequest, scim.TypeInvalidFilter)
	requireSCIMError(t, fixture.do(http.MethodGet, `/scim/v2/Groups?filter=displayName+eq+"a"+or+displayName+eq+"b"`, ""), http.StatusBadRequest, scim.TypeInvalidFilter)
	requireSCIMError(t, fixture.do(http.MethodPost, "/scim/v2/Users", "{not json"), http.StatusBadRequest, scim.TypeInvalidSyntax)
	requireSCIMError(t, fixture.do(http.MethodGet, "/scim/v2/Users/missing", ""), http.StatusNotFound, "")
}

func TestSCIMUserLifecycle(t *testing.T) {
	fixture := newSCIMFixture(t, scimTestConfig())
	created := fixture.do(http.MethodPost, "/scim/v2/Users", `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User"],
		"userName":"ada@example.com","externalId":"00u1","name":{"givenName":"Ada","familyName":"Lovelace"},
		"emails":[{"value":"ada@example.com","type":"work","primary":true}],"active":true}`)
	user := decodeSCIMBody[scim.User](t, created, http.StatusCreated)
	require.NotEmpty(t, user.ID)
	require.Equal(t, testSCIMBaseURL+"/Users/"+user.ID, created.Header().Get("Location"))
	require.Equal(t, user.Meta.Version, created.Header().Get("ETag"))
	require.True(t, user.IsActive())
	require.Equal(t, "Lovelace", user.Name.FamilyName)

	requireSCIMError(t, fixture.do(http.MethodPost, "/scim/v2/Users", `{"userName":"ADA@example.com"}`), http.StatusConflict, scim.TypeUniqueness)
	requireSCIMError(t, fixture.do(http.MethodPost, "/scim/v2/Users", `{"userName":"  "}`), http.StatusBadRequest, scim.TypeInvalidValue)

	for _, name := range []string{"bea@example.com", "cy@example.com"} {
		decodeSCIMBody[scim.User](t, fixture.do(http.MethodPost, "/scim/v2/Users", `{"userName":"`+name+`"}`), http.StatusCreated)
	}
	list := decodeSCIMBody[scim.ListResponse](t, fixture.do(http.MethodGet, `/scim/v2/Users?filter=userName+eq+"Ada@Example.com"`, ""), http.StatusOK)
	require.Equal(t, 1, list.TotalResults)
	list = decodeSCIMBody[scim.ListResponse](t, fixture.do(http.MethodGet, `/scim/v2/Users?filter=userName+eq+"nobody@example.com"`, ""), http.StatusOK)
	require.Zero(t, list.TotalResults)
	require.Empty(t, list.Resources)
	list = decodeSCIMBody[scim.ListResponse](t, fixture.do(http.MethodGet, "/scim/v2/Users?startIndex=1&count=2", ""), http.StatusOK)
	require.Equal(t, 3, list.TotalResults)
	require.Equal(t, 2, list.ItemsPerPage)
	list = decodeSCIMBody[scim.ListResponse](t, fixture.do(http.MethodGet, "/scim/v2/Users?startIndex=3&count=2", ""), http.StatusOK)
	require.Equal(t, 3, list.StartIndex)
	require.Equal(t, 1, list.ItemsPerPage)
	list = decodeSCIMBody[scim.ListResponse](t, fixture.do(http.MethodGet, "/scim/v2/Users?count=0", ""), http.StatusOK)
	require.Equal(t, 3, list.TotalResults, "count=0 answers the total alone")
	require.Empty(t, list.Resources)
	require.Empty(t, created.Header().Get("X-RateLimit-Limit"), "no SCIM request limit is set")

	path := "/scim/v2/Users/" + user.ID
	fetched := decodeSCIMBody[scim.User](t, fixture.do(http.MethodGet, path, ""), http.StatusOK)
	require.Equal(t, "00u1", fetched.ExternalID)

	// A PUT that omits active keeps the stored state.
	replaced := decodeSCIMBody[scim.User](t, fixture.do(http.MethodPut, path, `{"userName":"ada@example.com","displayName":"Ada L"}`), http.StatusOK)
	require.True(t, replaced.IsActive())
	require.Equal(t, "Ada L", replaced.DisplayName)
	require.NotEqual(t, user.Meta.Version, replaced.Meta.Version)

	// A stale If-Match is refused and changes nothing.
	requireSCIMError(t, fixture.do(http.MethodPatch, path, `{"Operations":[{"op":"replace","path":"displayName","value":"Stale"}]}`, "If-Match", user.Meta.Version), http.StatusPreconditionFailed, "")
	patched := decodeSCIMBody[scim.User](t, fixture.do(http.MethodPatch, path,
		`{"Operations":[{"op":"Replace","path":"active","value":"False"}]}`, "If-Match", replaced.Meta.Version), http.StatusOK)
	require.False(t, patched.IsActive())
	require.Equal(t, "Ada L", patched.DisplayName, "a PATCH keeps the attributes it does not name")

	require.Equal(t, http.StatusNoContent, fixture.do(http.MethodDelete, path, "").Code)
	requireSCIMError(t, fixture.do(http.MethodGet, path, ""), http.StatusNotFound, "")

	fixture.requireAudit(t, "scim_user.create", "scim_user.update", "scim_user.delete")
}

// TestSCIMConcurrentCreateAnswersUniqueness is the race that a read before
// the write could not close. Of concurrent creates of one userName in
// different case, one creates and every other answers 409 uniqueness.
func TestSCIMConcurrentCreateAnswersUniqueness(t *testing.T) {
	fixture := newSCIMFixture(t, scimTestConfig())
	const writers = 6
	responses := make([]*httptest.ResponseRecorder, writers)
	var start, done sync.WaitGroup
	start.Add(1)
	for i := range writers {
		done.Go(func() {
			start.Wait()
			name := "ada@example.com"
			if i%2 == 1 {
				name = "ADA@Example.com"
			}
			responses[i] = fixture.do(http.MethodPost, "/scim/v2/Users", `{"userName":"`+name+`"}`)
		})
	}
	start.Done()
	done.Wait()
	created := 0
	for _, response := range responses {
		if response.Code == http.StatusCreated {
			created++
			continue
		}
		requireSCIMError(t, response, http.StatusConflict, scim.TypeUniqueness)
	}
	require.Equal(t, 1, created)
	list := decodeSCIMBody[scim.ListResponse](t, fixture.do(http.MethodGet, "/scim/v2/Users", ""), http.StatusOK)
	require.Equal(t, 1, list.TotalResults)
}

// TestSCIMRequestLimitAnswers429 proves the SCIM request limit: it meters
// each token apart, it applies with the /v1 rate limit off, and its refusal
// is a SCIM message with the rate-limit headers.
func TestSCIMRequestLimitAnswers429(t *testing.T) {
	config := scimTestConfig()
	config.SCIMRequestsPerMinute = 2
	require.False(t, config.EnableRateLimiting)
	fixture := newSCIMFixture(t, config)

	for range 2 {
		response := fixture.do(http.MethodGet, "/scim/v2/Users", "")
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.Equal(t, "2", response.Header().Get("X-RateLimit-Limit"))
	}
	refused := fixture.do(http.MethodGet, "/scim/v2/Users", "")
	requireSCIMError(t, refused, http.StatusTooManyRequests, "")
	require.Equal(t, "0", refused.Header().Get("X-RateLimit-Remaining"))
	require.NotEmpty(t, refused.Header().Get("X-RateLimit-Reset"))
	require.NotEmpty(t, refused.Header().Get(headerRateLimitScope))
	retry, err := strconv.Atoi(refused.Header().Get("Retry-After"))
	require.NoError(t, err)
	require.Positive(t, retry)

	// A rotated token is a new caller with its own meter.
	next, _ := fixture.rotate(t)
	response := serveSCIM(fixture.server.Router(), http.MethodGet, "/scim/v2/Users", next, "")
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
}

func TestSCIMGroupLifecycle(t *testing.T) {
	fixture := newSCIMFixture(t, scimTestConfig())
	var ids []string
	for _, name := range []string{"ada@example.com", "bea@example.com"} {
		ids = append(ids, decodeSCIMBody[scim.User](t, fixture.do(http.MethodPost, "/scim/v2/Users", `{"userName":"`+name+`"}`), http.StatusCreated).ID)
	}
	created := fixture.do(http.MethodPost, "/scim/v2/Groups", `{"displayName":"Engineering","externalId":"g-1","members":[{"value":"`+ids[0]+`"}]}`)
	group := decodeSCIMBody[scim.Group](t, created, http.StatusCreated)
	require.Equal(t, []string{ids[0]}, group.MemberIDs())
	require.Equal(t, testSCIMBaseURL+"/Groups/"+group.ID, created.Header().Get("Location"))
	requireSCIMError(t, fixture.do(http.MethodPost, "/scim/v2/Groups", `{"displayName":"Engineering"}`), http.StatusConflict, scim.TypeUniqueness)
	requireSCIMError(t, fixture.do(http.MethodPost, "/scim/v2/Groups", `{"displayName":"Ghosts","members":[{"value":"nobody"}]}`), http.StatusBadRequest, scim.TypeInvalidValue)

	list := decodeSCIMBody[scim.ListResponse](t, fixture.do(http.MethodGet, `/scim/v2/Groups?filter=displayName+eq+"engineering"&excludedAttributes=members`, ""), http.StatusOK)
	require.Equal(t, 1, list.TotalResults)
	require.NotContains(t, list.Resources[0], "members")

	path := "/scim/v2/Groups/" + group.ID
	patched := decodeSCIMBody[scim.Group](t, fixture.do(http.MethodPatch, path, `{"Operations":[
		{"op":"add","path":"members","value":[{"value":"`+ids[1]+`"}]},
		{"op":"remove","path":"members[value eq \"`+ids[0]+`\"]"}]}`), http.StatusOK)
	require.Equal(t, []string{ids[1]}, patched.MemberIDs())
	user := decodeSCIMBody[scim.User](t, fixture.do(http.MethodGet, "/scim/v2/Users/"+ids[1], ""), http.StatusOK)
	require.Equal(t, []scim.GroupRef{{Value: group.ID, Display: "Engineering"}}, user.Groups)

	replaced := decodeSCIMBody[scim.Group](t, fixture.do(http.MethodPut, path, `{"displayName":"Platform","members":[{"value":"`+ids[0]+`"}]}`), http.StatusOK)
	require.Equal(t, "Platform", replaced.DisplayName)
	require.Equal(t, []string{ids[0]}, replaced.MemberIDs())

	require.Equal(t, http.StatusNoContent, fixture.do(http.MethodDelete, path, "").Code)
	requireSCIMError(t, fixture.do(http.MethodGet, path, ""), http.StatusNotFound, "")

	fixture.requireAudit(t, "scim_group.create", "scim_group.update", "scim_group.delete")
}

// requireAudit checks that the SCIM token is the actor of each action.
func (f scimFixture) requireAudit(t *testing.T, actions ...string) {
	t.Helper()
	page, err := f.trail.List(t.Context(), audit.Query{Actor: audit.ActorKeyPrefix + f.tokenID})
	require.NoError(t, err)
	recorded := map[string]bool{}
	for _, record := range page.Records {
		recorded[record.Action] = true
	}
	for _, action := range actions {
		require.True(t, recorded[action], "no %s record names the SCIM token", action)
	}
}

func TestSCIMTokenIsolation(t *testing.T) {
	fixture := newSCIMFixture(t, scimTestConfig())
	router := fixture.server.Router()

	for _, path := range []string{"/v1/models", "/api/v1/models", "/api/v1/admin/keys", "/api/v1/admin/scim"} {
		response := serveSCIM(router, http.MethodGet, path, fixture.token, "")
		require.Equal(t, http.StatusForbidden, response.Code, "%s %s", path, response.Body.String())
	}
	requireSCIMError(t, serveSCIM(router, http.MethodGet, "/scim/v2/Users", fixture.admin, ""), http.StatusForbidden, "")
	missing := serveSCIM(router, http.MethodGet, "/scim/v2/Users", "", "")
	requireSCIMError(t, missing, http.StatusUnauthorized, "")
	require.Equal(t, `Bearer realm="scim"`, missing.Header().Get("WWW-Authenticate"))
	requireSCIMError(t, serveSCIM(router, http.MethodGet, "/scim/v2/Users", "sk-unknown", ""), http.StatusUnauthorized, "")

	// The generic key endpoints neither issue the scope nor change a key in
	// either direction.
	response := serveSCIM(router, http.MethodPost, "/api/v1/admin/keys", fixture.admin, `{"name":"sneak","scopes":["scim"]}`)
	require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
	response = serveSCIM(router, http.MethodPut, "/api/v1/admin/keys/admin", fixture.admin, `{"scopes":["scim"]}`)
	require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
	response = serveSCIM(router, http.MethodPut, "/api/v1/admin/keys/"+fixture.tokenID, fixture.admin, `{"scopes":["admin"]}`)
	require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())

	// A rotation revokes the earlier token, and the status lists one.
	next, nextID := fixture.rotate(t)
	requireSCIMError(t, serveSCIM(router, http.MethodGet, "/scim/v2/Users", fixture.token, ""), http.StatusUnauthorized, "")
	require.Equal(t, http.StatusOK, serveSCIM(router, http.MethodGet, "/scim/v2/Users", next, "").Code)
	var status struct {
		Configured bool   `json:"configured"`
		BaseURL    string `json:"base_url"`
		Tokens     []struct {
			ID string `json:"id"`
		} `json:"tokens"`
	}
	response = serveSCIM(router, http.MethodGet, "/api/v1/admin/scim", fixture.admin, "")
	require.Equal(t, http.StatusOK, response.Code)
	require.NotContains(t, response.Body.String(), next, "the status never returns a secret")
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &status))
	require.True(t, status.Configured)
	require.Equal(t, testSCIMBaseURL, status.BaseURL)
	require.Len(t, status.Tokens, 1)
	require.Equal(t, nextID, status.Tokens[0].ID)

	page, err := fixture.trail.List(t.Context(), audit.Query{Action: "scim_token.revoke"})
	require.NoError(t, err)
	require.Len(t, page.Records, 1)
	require.Equal(t, fixture.tokenID, page.Records[0].Subject)
	require.Equal(t, audit.ActorKeyPrefix+"admin", page.Records[0].Actor)
}

func TestSCIMTokenRequiredWhenAuthenticationIsDisabled(t *testing.T) {
	config := scimTestConfig()
	config.AuthMode = authmode.Disabled
	server := newTestServer(t, config, withTestDirectory(testDirectory{}))
	requireSCIMError(t, serveSCIM(server.Router(), http.MethodGet, "/scim/v2/Users", "", ""), http.StatusUnauthorized, "")
}

func TestSCIMUnconfiguredDirectoryAnswers503(t *testing.T) {
	server := newTestServer(t, scimTestConfig())
	admin := createServerAPIKey(t, server, "admin", []string{apikey.ScopeAdmin})
	response := serveSCIM(server.Router(), http.MethodPost, "/api/v1/admin/scim/token", admin, "")
	require.Equal(t, http.StatusServiceUnavailable, response.Code, response.Body.String())
}

func TestCachedAuthorizationRefusesSCIMToken(t *testing.T) {
	middleware, keys, _ := cachedAuthFixture(t, storage.NewMockStore(), func() (time.Time, bool) { return time.Now(), true })
	issuer, err := apikey.NewIssuer(keys)
	require.NoError(t, err)
	issued, err := issuer.IssueSCIM(t.Context(), "scim")
	require.NoError(t, err)
	handler := middleware.RequireAPIKey(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	response := serveSCIM(handler, http.MethodGet, "/v1/models", issued.Secret, "")
	require.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
}

// directorySessionFixture is an identity session for a directory user behind
// the cached authorization layer, with the SCIM routes beside it.
type directorySessionFixture struct {
	middleware *AuthMiddleware
	people     identity.Repositories
	scim       http.Handler
	token      string
	cookie     string
}

func newDirectorySessionFixture(t *testing.T) directorySessionFixture {
	t.Helper()
	var fixture directorySessionFixture
	middleware, keys, accounts := cachedAuthFixture(t, storage.NewMockStore(), func() (time.Time, bool) { return time.Now(), true },
		func(people identity.Repositories) { fixture.people = people })
	fixture.middleware = middleware
	_, err := accounts.Create(t.Context(), account.Account{ID: "account-one", Name: "account-one", Active: true})
	require.NoError(t, err)
	_, err = fixture.people.Users.Create(t.Context(), identity.User{
		ID: "person", Subject: "test:person", Email: "person@example.com",
		Directory: &identity.DirectoryProfile{UserName: "person@example.com"},
	})
	require.NoError(t, err)
	_, err = fixture.people.AccountGrants.Add(t.Context(), identity.AccountGrant{AccountID: "account-one", UserID: "person"})
	require.NoError(t, err)

	directory, err := identity.NewDirectory(fixture.people, identity.RoleMapping{AdminGroups: []string{"starport-admins"}})
	require.NoError(t, err)
	handler := controllers.NewControllers(controllers.Config{Directory: directory, SCIMBaseURL: testSCIMBaseURL, APIKeys: keys}).SCIM
	router := chi.NewRouter()
	router.Route(SCIMBasePath, func(r chi.Router) { mountSCIM(r, middleware, unmetered, handler) })
	fixture.scim = router
	issuer, err := apikey.NewIssuer(keys)
	require.NoError(t, err)
	issued, err := issuer.IssueSCIM(t.Context(), "scim")
	require.NoError(t, err)
	fixture.token = issued.Secret

	gate := localauth.NewGate(sessionToken(t, 1), "127.0.0.1")
	gate.UseIdentityProvider(signedTestIdentity{})
	fixture.cookie, _, err = gate.MintSession(localauth.GrantIdentity, localauth.GrantRequest{Claim: "verified-test-claim"}, time.Now())
	require.NoError(t, err)
	middleware.AcceptSessions(gate)
	return fixture
}

// unmetered is a SCIM request limit that admits every request.
func unmetered(next http.Handler) http.Handler { return next }

func (f directorySessionFixture) do(t *testing.T, method, path, body string, status int) *httptest.ResponseRecorder {
	t.Helper()
	response := serveSCIM(f.scim, method, path, f.token, body)
	require.Equal(t, status, response.Code, response.Body.String())
	return response
}

func TestSCIMDeactivationRevokesLiveSession(t *testing.T) {
	fixture := newDirectorySessionFixture(t)
	status, live := identityRequest(fixture.middleware, fixture.cookie, "", false)
	require.Equal(t, http.StatusOK, status)

	fixture.do(t, http.MethodPatch, "/scim/v2/Users/person", `{"Operations":[{"op":"replace","value":{"active":false}}]}`, http.StatusOK)
	require.ErrorIs(t, inference.CheckPermission(live), authorization.ErrWithdrawn, "the request already in flight loses its permission")
	status, _ = identityRequest(fixture.middleware, fixture.cookie, "", false)
	require.Equal(t, http.StatusForbidden, status)
	grants, err := fixture.people.AccountGrants.ListByUser(t.Context(), "person")
	require.NoError(t, err)
	require.Len(t, grants, 1, "deactivation withholds the grant and keeps it")

	fixture.do(t, http.MethodPatch, "/scim/v2/Users/person", `{"Operations":[{"op":"replace","path":"active","value":true}]}`, http.StatusOK)
	status, _ = identityRequest(fixture.middleware, fixture.cookie, "", false)
	require.Equal(t, http.StatusOK, status, "reactivation restores the kept grant")

	fixture.do(t, http.MethodDelete, "/scim/v2/Users/person", "", http.StatusNoContent)
	status, _ = identityRequest(fixture.middleware, fixture.cookie, "", false)
	require.Equal(t, http.StatusForbidden, status)
}

func TestSCIMGroupMembershipMapsTheRole(t *testing.T) {
	fixture := newDirectorySessionFixture(t)
	status, _ := identityRequest(fixture.middleware, fixture.cookie, "", true)
	require.Equal(t, http.StatusForbidden, status)

	created := fixture.do(t, http.MethodPost, "/scim/v2/Groups", `{"displayName":"starport-admins","members":[{"value":"person"}]}`, http.StatusCreated)
	var group scim.Group
	require.NoError(t, json.Unmarshal(created.Body.Bytes(), &group))
	status, _ = identityRequest(fixture.middleware, fixture.cookie, "", true)
	require.Equal(t, http.StatusOK, status, "a member of the mapped group is an admin")

	fixture.do(t, http.MethodPatch, "/scim/v2/Groups/"+group.ID, `{"Operations":[{"op":"remove","path":"members[value eq \"person\"]"}]}`, http.StatusOK)
	status, _ = identityRequest(fixture.middleware, fixture.cookie, "", true)
	require.Equal(t, http.StatusForbidden, status, "leaving the mapped group removes the admin role")
}

func TestSCIMRoleChangeIsAudited(t *testing.T) {
	fixture := newSCIMFixture(t, scimTestConfig())
	user := decodeSCIMBody[scim.User](t, fixture.do(http.MethodPost, "/scim/v2/Users", `{"userName":"ada@example.com"}`), http.StatusCreated)
	decodeSCIMBody[scim.Group](t, fixture.do(http.MethodPost, "/scim/v2/Groups", `{"displayName":"starport-admins","members":[{"value":"`+user.ID+`"}]}`), http.StatusCreated)
	fixture.requireAudit(t, "scim_group.create", "user_role.map")
	stored, err := fixture.people.Users.GetByID(t.Context(), user.ID)
	require.NoError(t, err)
	require.Equal(t, identity.RoleAdmin, stored.User.EffectiveRole())
}

func TestManagedTeamRefusesConsoleChanges(t *testing.T) {
	fixture := newSCIMFixture(t, scimTestConfig())
	user := decodeSCIMBody[scim.User](t, fixture.do(http.MethodPost, "/scim/v2/Users", `{"userName":"ada@example.com"}`), http.StatusCreated)
	group := decodeSCIMBody[scim.Group](t, fixture.do(http.MethodPost, "/scim/v2/Groups", `{"displayName":"Engineering"}`), http.StatusCreated)
	router := fixture.server.Router()
	team := "/api/v1/admin/teams/" + group.ID
	for _, request := range []struct{ method, path, body string }{
		{http.MethodPut, team, `{"name":"Renamed"}`},
		{http.MethodDelete, team, ""},
		{http.MethodPut, team + "/members/" + user.ID, ""},
		{http.MethodDelete, team + "/members/" + user.ID, ""},
	} {
		response := serveSCIM(router, request.method, request.path, fixture.admin, request.body)
		require.Equal(t, http.StatusConflict, response.Code, "%s %s %s", request.method, request.path, response.Body.String())
	}
	response := serveSCIM(router, http.MethodPut, team, fixture.admin, `{"name":"Engineering","budget":{"limit":1000000,"interval":"month"}}`)
	require.Equal(t, http.StatusOK, response.Code, "a budget change on a managed team is allowed: %s", response.Body.String())
	response = serveSCIM(router, http.MethodPost, "/api/v1/admin/account-grants", fixture.admin, `{"account_id":"account-one","team_id":"`+group.ID+`"}`)
	require.Equal(t, http.StatusCreated, response.Code, "an account grant to a managed team is allowed: %s", response.Body.String())
}
