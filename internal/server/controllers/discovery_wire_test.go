package controllers

import (
	"encoding/json/v2"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/agentstation/starmap/pkg/catalogs"
	"github.com/agentstation/starport/internal/catalog"
	"github.com/stretchr/testify/require"
)

var updateDiscoveryGolden = flag.Bool("update-discovery-golden", false, "rewrite the discovery wire golden file")

// TestDiscoveryWireFormatGolden pins the discovery response bytes that the handler writes.
func TestDiscoveryWireFormatGolden(t *testing.T) {
	routable := catalogs.OfferingKey{ProviderID: "openai", ProviderModelID: "gpt-routable"}
	supported := map[catalogs.OfferingKey][]catalogs.ProviderOperation{
		routable: {catalogs.ProviderOperationChatCompletions, catalogs.ProviderOperationEmbeddings},
	}
	models := []catalog.DiscoveredModel{
		{
			Definition: catalogs.ModelDefinition{ID: "family/model", Name: "Model", Description: "A described model."},
			Offerings: []catalogs.ProviderOffering{
				{
					ProviderID: routable.ProviderID, ProviderModelID: routable.ProviderModelID,
					Availability: catalogs.OfferingAvailabilityAvailable, Lifecycle: catalogs.OfferingLifecycleActive,
					Service: catalogs.ProviderOfferingServiceCapabilities{Operations: []catalogs.ProviderOperation{catalogs.ProviderOperationChatCompletions, catalogs.ProviderOperationAudioSpeech}},
				},
				{
					ProviderID: "other", ProviderModelID: "no-operations",
					Availability: catalogs.OfferingAvailabilityUnknown, Lifecycle: catalogs.OfferingLifecycleUnknown,
				},
			},
		},
		{Definition: catalogs.ModelDefinition{ID: "family/empty", Name: "Empty"}},
	}
	response := discoveryResponse{GenerationID: "generation-1", Models: make([]discoveryModel, 0, len(models))}
	for _, model := range models {
		response.Models = append(response.Models, newDiscoveryModel(model, supported))
	}
	encoded, err := json.Marshal(response)
	require.NoError(t, err)
	encoded = append(encoded, '\n')
	path := filepath.Join("testdata", "discovery_response.golden.json")
	if *updateDiscoveryGolden {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, encoded, 0o644))
	}
	expected, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, string(expected), string(encoded))
}
