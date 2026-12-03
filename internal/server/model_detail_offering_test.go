package server

import (
	"encoding/json/v2"
	"net/http"
	"testing"

	"github.com/agentstation/starmap"
	"github.com/agentstation/starmap/pkg/catalogs"
	"github.com/stretchr/testify/require"

	"github.com/agentstation/starport/internal/account"
	runtimecatalog "github.com/agentstation/starport/internal/catalog"
	"github.com/agentstation/starport/internal/providers/connectors"
	"github.com/agentstation/starport/internal/registry"
)

// TestModelDetailResolvesPermittedExactOffering holds model detail to the
// names the disclosure policy permits. A permitted exact provider offering
// name renders the canonical model it serves; the list names that canonical
// ID, so the detail used to answer 404 for a name the caller may use. An
// offering the policy does not permit still reads as an unknown model, also
// when its canonical model is visible through another offering.
func TestModelDetailResolvesPermittedExactOffering(t *testing.T) {
	builder := catalogs.NewEmpty()
	author := catalogs.Author{ID: "author", Name: "Author"}
	require.NoError(t, builder.SetAuthor(author))
	features := &catalogs.ModelFeatures{Modalities: catalogs.ModelModalities{
		Input:  []catalogs.ModelModality{catalogs.ModelModalityText},
		Output: []catalogs.ModelModality{catalogs.ModelModalityText},
	}}
	require.NoError(t, builder.SetAuthorModel("author", catalogs.Model{
		ID: "current+variant", Name: "Current", Authors: []catalogs.Author{author}, Features: features,
	}))
	for provider, model := range map[catalogs.ProviderID]string{"acme": "opaque/model@002", "beta": "hidden/model@003"} {
		require.NoError(t, builder.SetProvider(catalogs.Provider{ID: provider, Name: string(provider), Inference: &catalogs.ProviderInference{
			BaseURL: "https://" + string(provider) + ".test/v1",
			Endpoints: []catalogs.ProviderInferenceEndpoint{{
				Operation: catalogs.ProviderOperationChatCompletions, Type: catalogs.EndpointTypeOpenAI, Path: "/chat/completions",
			}},
		}, Models: map[string]*catalogs.Model{model: {
			ID: model, ModelRef: "author/current+variant", Name: "Serving", Status: catalogs.ModelStatusActive, Features: features,
		}}}))
	}
	accepted, err := builder.Build()
	require.NoError(t, err)
	plane, err := runtimecatalog.Open(aliasHTTPSource{state: starmap.CatalogState{
		Catalog: accepted, GenerationID: "exact-offering-detail", Sequence: 1,
	}})
	require.NoError(t, err)
	registrations := make([]registry.Registration, 0, 2)
	for _, provider := range []string{"acme", "beta"} {
		registrations = append(registrations, registry.Registration{
			Provider:      provider,
			Connector:     connectors.NewMockConnector(connectors.ProviderConfig{}),
			Operations:    []catalogs.ProviderOperation{catalogs.ProviderOperationChatCompletions},
			EndpointTypes: []catalogs.EndpointType{catalogs.EndpointTypeOpenAI},
		})
	}
	reg, err := registry.Open(plane, registrations)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, reg.Close()) })
	s := newTestServer(t, &Config{MaxRequestSize: 1 << 20}, func(config *testServerConfig) { config.runtimeRegistry = reg })
	secret := createServerAPIKey(t, s, "offering-reader", []string{"models:read"})
	record, err := s.accounts.GetByID(t.Context(), account.DefaultID)
	require.NoError(t, err)
	record.Account.Access = []account.ProviderAccess{{Provider: "acme"}}
	_, err = s.accounts.Update(t.Context(), record.Account, record.Revision)
	require.NoError(t, err)

	for _, prefix := range []string{"/v1", "/api/v1"} {
		t.Run(prefix, func(t *testing.T) {
			for _, name := range []string{"author%2Fcurrent+variant", "acme%2Fopaque%2Fmodel@002"} {
				response := serveAuthorized(s, http.MethodGet, prefix+"/models/"+name, secret, t.Context())
				require.Equal(t, http.StatusOK, response.Code, "%s: %s", name, response.Body.String())
				var model struct {
					ID string `json:"id"`
				}
				require.NoError(t, json.Unmarshal(response.Body.Bytes(), &model))
				require.Equal(t, "author/current+variant", model.ID, name)
			}

			hidden := serveAuthorized(s, http.MethodGet, prefix+"/models/beta%2Fhidden%2Fmodel@003", secret, t.Context())
			require.Equal(t, http.StatusNotFound, hidden.Code, hidden.Body.String())
			require.NotContains(t, hidden.Body.String(), "author/current+variant")
		})
	}
}
