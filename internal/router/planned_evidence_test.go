package router

import (
	"context"
	"testing"
	"time"

	"github.com/agentstation/starmap"
	"github.com/agentstation/starmap/pkg/catalogs"
	"github.com/stretchr/testify/require"

	"github.com/agentstation/starport/internal/availability"
	runtimecatalog "github.com/agentstation/starport/internal/catalog"
	"github.com/agentstation/starport/internal/providers/connectors"
	"github.com/agentstation/starport/internal/providers/keyring"
	"github.com/agentstation/starport/internal/registry"
)

// TestResponseEvidenceKeepsThePlannedSnapshot keeps the served route in the usage evidence.
// A circuit that opens during the provider call must not remove that route from the evidence.
func TestResponseEvidenceKeepsThePlannedSnapshot(t *testing.T) {
	for _, streaming := range []bool{false, true} {
		name := "non-streaming"
		if streaming {
			name = "streaming"
		}
		t.Run(name, func(t *testing.T) {
			plane, router := plannedEvidenceRouter(t)
			request := (&endpointBindingFixture{}).request(keyring.OperatorFirst)
			request.ChatRequest.Stream = streaming

			var modelUsed string
			var evidence *runtimecatalog.RoutableSnapshot
			if streaming {
				stream, err := router.RouteStream(t.Context(), request)
				require.NoError(t, err)
				t.Cleanup(func() { _ = stream.Close() })
				streamEvidence, ok := stream.(StreamEvidence)
				require.True(t, ok)
				modelUsed, evidence = "acme/opaque/model@001", streamEvidence.CatalogSnapshot()
			} else {
				response, err := router.RouteWithFallback(t.Context(), request)
				require.NoError(t, err)
				modelUsed, evidence = response.ModelUsed, response.CatalogSnapshot
			}

			_, routable := plane.Current().ResolveRoute(modelUsed)
			require.False(t, routable, "the open circuit must remove the route from new snapshots")
			require.NotNil(t, evidence)
			_, found := evidence.ResolveRoute(modelUsed)
			require.True(t, found, "usage pricing resolves the served route through the evidence snapshot")
		})
	}
}

// plannedEvidenceRouter returns a router whose connector opens the served offering's circuit during each call.
func plannedEvidenceRouter(t *testing.T) (*runtimecatalog.ControlPlane, ModelRouter) {
	t.Helper()
	catalog, profile := endpointBindingCatalog(t)
	plane, err := runtimecatalog.Open(endpointBindingCatalogSource{state: starmap.CatalogState{
		Catalog: catalog, GenerationID: "planned-evidence", Sequence: 1,
		GeneratedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
	}})
	require.NoError(t, err)
	openCircuit := func() {
		require.NoError(t, plane.PublishAvailability(availability.Snapshot{Revision: 1, Records: []availability.Record{{
			Offering: availability.Offering{ProviderID: "acme", ProviderModelID: "opaque/model@001"},
			State:    availability.StateOpen,
		}}}))
	}
	connector := &mockConnector{
		name: "acme",
		chatFunc: func(_ context.Context, request *connectors.ChatRequest) (*connectors.ChatResponse, error) {
			openCircuit()
			return &connectors.ChatResponse{ID: "response", Model: request.Model}, nil
		},
		chatStreamFunc: func(_ context.Context, request *connectors.ChatRequest) (connectors.ChatStream, error) {
			openCircuit()
			return &delayedChatStream{chunks: []connectors.ChatStreamChunk{{
				ID: "response", Model: request.Model,
				Choices: []connectors.StreamChoice{{Delta: connectors.MessageDelta{Content: "ok"}}},
			}}}, nil
		},
	}
	operator := &bindingMaterialSource{material: endpointBindingMaterial(
		profile, "operator", "https://operator.example", "operator-project",
	)}
	runtimeRegistry, err := registry.Open(plane, []registry.Registration{{
		Provider: "acme", Connector: connector,
		Operations:      []catalogs.ProviderOperation{catalogs.ProviderOperationChatCompletions},
		EndpointTypes:   []catalogs.EndpointType{catalogs.EndpointTypeOpenAI},
		OperatorBaseURL: "https://operator.example",
		OperatorSource:  operator,
		RequiresAuth:    true,
	}})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, runtimeRegistry.Close()) })
	return plane, New(&endpointBindingRegistry{registry: runtimeRegistry}, WithCatalog(plane))
}
