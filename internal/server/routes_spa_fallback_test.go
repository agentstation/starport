package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentstation/starport/internal/apikey"
)

// TestAnUnknownConsolePathOpensTheShell is the C10 contract. A reader who
// mistypes a console address gets the shell, which renders its own not-found
// page with the navigation. A client of the HTTP API still gets the JSON 404
// it can parse, because the server owns the API prefixes.
func TestAnUnknownConsolePathOpensTheShell(t *testing.T) {
	server := docsTestServer(t)

	for _, target := range []string{"/no-such-page", "/keys/no/such/key"} {
		response := getDocsTestRoute(t, server, target)
		require.Equal(t, http.StatusOK, response.Code, target)
		assert.Contains(t, response.Header().Get("Content-Type"), "text/html", target)
		assert.Contains(t, response.Body.String(), "<title>console</title>", target)
	}
}

func TestAnUnknownAPIPathStaysAJSONNotFound(t *testing.T) {
	server := docsTestServer(t)
	secret := createServerAPIKey(t, server, "fallback-reader", apikey.DefaultAnonymousScopes())

	for _, target := range []string{"/api/v1/nope", "/v1/nope", "/api/nope", "/console/nope", "/favicon.ico",
		"/scim", "/scim/Users", "/scim/v1/Users", "/.well-known/openid-configuration",
	} {
		t.Run(target, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, target, nil)
			request.Header.Set("Authorization", "Bearer "+secret)
			response := httptest.NewRecorder()
			server.Router().ServeHTTP(response, request)

			require.Equal(t, http.StatusNotFound, response.Code, response.Body.String())
			assert.Contains(t, response.Header().Get("Content-Type"), "application/json")
			assert.NotContains(t, response.Body.String(), "<title>console</title>")
		})
	}
}

// A missing build asset must not answer with the shell. A browser that asked
// for a script and got HTML would report a MIME error, not the missing file.
func TestAMissingAssetIsNotTheShell(t *testing.T) {
	server := docsTestServer(t)

	for _, target := range []string{"/assets/missing.js", "/docs/missing.css"} {
		response := getDocsTestRoute(t, server, target)
		require.Equal(t, http.StatusNotFound, response.Code, target)
		assert.NotContains(t, response.Header().Get("Content-Type"), "text/html", target)
		assert.NotContains(t, response.Body.String(), "<title>console</title>", target)
	}
}

func TestOnlyAWholeSegmentMarksAGatewayPath(t *testing.T) {
	for path, gateway := range map[string]bool{
		"/v1":                               true,
		"/v1/models":                        true,
		"/api/v1/nope":                      true,
		"/healthz":                          false,
		"/v1beta":                           false,
		"/scim/Users":                       true,
		"/scimitar":                         false,
		"/.well-known/openid-configuration": true,
		"/apis":                             false,
		"/keys":                             false,
		"/":                                 false,
	} {
		assert.Equal(t, gateway, isGatewayEndpointPath(path), path)
	}
}
