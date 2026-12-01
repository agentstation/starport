package catalog

import (
	"testing"
	"time"

	"github.com/agentstation/starmap"
	"github.com/agentstation/starmap/pkg/catalogs"
	"github.com/stretchr/testify/require"
)

// TestRouteTokenizerReadsTheCatalogFact proves the tokenizer family comes from the routed definition.
func TestRouteTokenizerReadsTheCatalogFact(t *testing.T) {
	for _, test := range []struct {
		name     string
		fact     catalogs.Tokenizer
		expected string
	}{
		{"fact present", catalogs.TokenizerGPT, "gpt"},
		{"fact absent", "", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			snapshot := tokenizerSnapshot(t, test.fact)
			model, tokenizer, ok := snapshot.RouteTokenizer("provider/opaque/model@001")
			require.True(t, ok)
			require.Equal(t, "opaque/model@001", model)
			require.Equal(t, test.expected, tokenizer)

			model, tokenizer, ok = snapshot.RouteTokenizer("author/model")
			require.True(t, ok)
			require.Equal(t, "opaque/model@001", model)
			require.Equal(t, test.expected, tokenizer)
		})
	}
}

func TestRouteTokenizerRefusesAnUnknownRoute(t *testing.T) {
	snapshot := tokenizerSnapshot(t, catalogs.TokenizerGPT)
	model, tokenizer, ok := snapshot.RouteTokenizer("provider/missing")
	require.False(t, ok)
	require.Empty(t, model)
	require.Empty(t, tokenizer)

	var empty *RoutableSnapshot
	_, _, ok = empty.RouteTokenizer("provider/opaque/model@001")
	require.False(t, ok)
}

func tokenizerSnapshot(t *testing.T, tokenizer catalogs.Tokenizer) *RoutableSnapshot {
	t.Helper()
	plane, err := Open(&mutationSource{state: starmap.CatalogState{
		Catalog: mutationCatalog(t, mutationFacts{
			definitionName: "Tokenizer definition",
			operation:      catalogs.ProviderOperationChatCompletions,
			protocol:       catalogs.EndpointTypeOpenAI,
			baseURL:        "https://provider.test",
			path:           "/chat",
			inputPrice:     1,
			tokenizer:      tokenizer,
		}),
		GenerationID: "generation-tokenizer", Sequence: 1,
		GeneratedAt: time.Date(2026, 8, 3, 12, 0, 0, 0, time.UTC),
	}})
	require.NoError(t, err)
	require.NoError(t, plane.SetAdapter(AdapterAvailability{
		ProviderID: "provider", Registered: true,
		Operations:    []catalogs.ProviderOperation{catalogs.ProviderOperationChatCompletions},
		EndpointTypes: []catalogs.EndpointType{catalogs.EndpointTypeOpenAI},
	}))
	return plane.Current()
}
