package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"

	"github.com/agentstation/starport/internal/apikey"
)

// auditorReadable is every admin route an auditor (admin:read) reads. Each
// one was checked to disclose no credential value: a key listing strips the
// hash, the webhook summary redacts its secret, and the configuration
// report redacts every secret setting. A GET added to the admin plane
// fails TestAuditorReadsTheAdminPlaneAndChangesNothing until it is named
// here, so a new read is a decision and not an accident.
var auditorReadable = map[string]bool{
	"/api/v1/admin/info":                             true,
	"/api/v1/admin/catalog/status":                   true,
	"/api/v1/admin/keys":                             true,
	"/api/v1/admin/keys/{key_id}":                    true,
	"/api/v1/admin/accounts":                         true,
	"/api/v1/admin/accounts/{account_id}":            true,
	"/api/v1/admin/account-templates":                true,
	"/api/v1/admin/account-templates/{template_id}":  true,
	"/api/v1/admin/users":                            true,
	"/api/v1/admin/users/{user_id}/grants":           true,
	"/api/v1/admin/users/{user_id}/accounts":         true,
	"/api/v1/admin/teams":                            true,
	"/api/v1/admin/teams/{team_id}/members":          true,
	"/api/v1/admin/teams/{team_id}/grants":           true,
	"/api/v1/admin/scim":                             true,
	"/api/v1/admin/metrics":                          true,
	"/api/v1/admin/webhooks":                         true,
	"/api/v1/admin/activity":                         true,
	"/api/v1/admin/activity/export":                  true,
	"/api/v1/admin/audit":                            true,
	"/api/v1/admin/audit/verify":                     true,
	"/api/v1/admin/audit/export":                     true,
	"/api/v1/admin/providers":                        true,
	"/api/v1/admin/providers/{provider}/incidents":   true,
	"/api/v1/admin/catalog/refreshes/{run_id}":       true,
	"/api/v1/admin/config/schema":                    true,
	"/api/v1/admin/config/effective":                 true,
	"/api/v1/admin/config/operations/{operation_id}": true,
}

type adminRoute struct {
	method, pattern string
}

// adminRoutes walks the router for every route under /api/v1/admin.
func adminRoutes(t *testing.T, server *Server) []adminRoute {
	t.Helper()
	var routes []adminRoute
	err := chi.Walk(server.router, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		pattern := strings.TrimSuffix(strings.ReplaceAll(route, "/*", ""), "/")
		if strings.HasPrefix(pattern, "/api/v1/admin/") {
			routes = append(routes, adminRoute{method: method, pattern: pattern})
		}
		return nil
	})
	require.NoError(t, err)
	require.NotEmpty(t, routes)
	return routes
}

var routeParameter = regexp.MustCompile(`\{[^}]+\}`)

func callAdminRoute(server *Server, route adminRoute, secret string) *httptest.ResponseRecorder {
	path := routeParameter.ReplaceAllString(route.pattern, "p")
	request := httptest.NewRequest(route.method, path, strings.NewReader("{}"))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+secret)
	recorder := httptest.NewRecorder()
	server.Router().ServeHTTP(recorder, request)
	return recorder
}

// TestAuditorReadsTheAdminPlaneAndChangesNothing walks every admin route.
// An auditor's read of a named route passes the guard. Every other method
// and every unnamed read refuses an auditor before the handler runs. A
// member reaches nothing.
func TestAuditorReadsTheAdminPlaneAndChangesNothing(t *testing.T) {
	server := newTestServer(t, &Config{Port: 7827, Host: "127.0.0.1", MaxRequestSize: 1 << 20})
	auditor := createServerAPIKey(t, server, "auditor", []string{"models:read", apikey.ScopeAdminRead})
	member := createServerAPIKey(t, server, "member", apikey.DefaultAnonymousScopes())
	admin := createServerAPIKey(t, server, "admin", []string{apikey.ScopeAdmin})

	seen := map[string]bool{}
	for _, route := range adminRoutes(t, server) {
		t.Run(route.method+" "+route.pattern, func(t *testing.T) {
			readable := route.method == http.MethodGet && auditorReadable[route.pattern]
			if readable {
				seen[route.pattern] = true
			}

			response := callAdminRoute(server, route, auditor)
			if readable {
				require.NotEqual(t, http.StatusUnauthorized, response.Code, response.Body.String())
				require.NotEqual(t, http.StatusForbidden, response.Code, response.Body.String())
			} else {
				require.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
				require.Contains(t, response.Body.String(), "Admin access required")
			}

			response = callAdminRoute(server, route, member)
			require.Equal(t, http.StatusForbidden, response.Code, response.Body.String())

			if route.method == http.MethodGet {
				response = callAdminRoute(server, route, admin)
				require.NotEqual(t, http.StatusForbidden, response.Code, response.Body.String())
			}
		})
	}
	for pattern := range auditorReadable {
		require.True(t, seen[pattern], "the auditor list names %s, which no admin GET route serves", pattern)
	}
}

// TestAccessReportsTheCallersAdminPlane holds the answer the console reads
// to decide which controls to draw.
func TestAccessReportsTheCallersAdminPlane(t *testing.T) {
	server := newTestServer(t, &Config{Port: 7827, Host: "127.0.0.1", MaxRequestSize: 1 << 20})
	for scopes, want := range map[string]apikey.AdminAccess{
		"models:read":                         apikey.AdminAccessNone,
		apikey.ScopeAdminRead:                 apikey.AdminAccessRead,
		apikey.ScopeAdmin:                     apikey.AdminAccessWrite,
		apikey.ScopeAdminRead + " " + "admin": apikey.AdminAccessWrite,
	} {
		secret := createServerAPIKey(t, server, "access-"+strings.ReplaceAll(strings.ReplaceAll(scopes, ":", "-"), " ", "-"), strings.Fields(scopes))
		response := serveAuthorized(server, http.MethodGet, "/api/v1/auth/access", secret, t.Context())
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		var body struct {
			AdminAccess apikey.AdminAccess `json:"admin_access"`
		}
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
		require.Equal(t, want, body.AdminAccess, scopes)
	}

	keyless := httptest.NewRecorder()
	server.Router().ServeHTTP(keyless, httptest.NewRequest(http.MethodGet, "/api/v1/auth/access", nil))
	require.Equal(t, http.StatusUnauthorized, keyless.Code)
}

// TestDisabledAuthenticationKeepsTheAdminReadPlaneClosed extends the
// auth-disabled boundary to the read half: the anonymous caller reads no
// admin route and the access answer says so.
func TestDisabledAuthenticationKeepsTheAdminReadPlaneClosed(t *testing.T) {
	server := newTestServer(t, unauthenticatedConfig())
	for _, path := range []string{"/api/v1/admin/audit", "/api/v1/admin/users", "/api/v1/admin/info"} {
		response := doRequest(t, server, http.MethodGet, path)
		require.Equal(t, http.StatusForbidden, response.Code, path)
	}
	response := doRequest(t, server, http.MethodGet, "/api/v1/auth/access")
	require.Equal(t, http.StatusOK, response.Code)
	require.JSONEq(t, `{"admin_access":"none"}`, response.Body.String())
}

// TestAuditorReachesNoCredentialPlane keeps admin:read off the shared
// provider credentials, which stay behind admin outside the admin plane.
func TestAuditorReachesNoCredentialPlane(t *testing.T) {
	server := newTestServer(t, &Config{Port: 7827, Host: "127.0.0.1", MaxRequestSize: 1 << 20})
	auditor := createServerAPIKey(t, server, "auditor", []string{"models:read", apikey.ScopeAdminRead})
	admin := createServerAPIKey(t, server, "admin", []string{apikey.ScopeAdmin})
	for _, path := range []string{
		"/api/v1/providers/openai/credentials",
		"/api/v1/providers/openai/credentials/p",
	} {
		response := serveAuthorized(server, http.MethodGet, path, auditor, t.Context())
		require.Equal(t, http.StatusForbidden, response.Code, path)
		response = serveAuthorized(server, http.MethodGet, path, admin, t.Context())
		require.NotEqual(t, http.StatusForbidden, response.Code, path)
	}
}
