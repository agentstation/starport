package proxy

import (
	"strings"
	"testing"
	"time"

	"github.com/agentstation/starmap"
	starmapcatalogs "github.com/agentstation/starmap/pkg/catalogs"
	"github.com/stretchr/testify/require"

	runtimecatalog "github.com/agentstation/starport/internal/catalog"
	"github.com/agentstation/starport/internal/inference"
	"github.com/agentstation/starport/internal/tokenize"
)

// TestStreamUsageCountsWithTheCatalogTokenizer proves the synthesized count follows the routed tokenizer fact.
func TestStreamUsageCountsWithTheCatalogTokenizer(t *testing.T) {
	const routeID = "provider/gpt-4-turbo"
	messages := []inference.Message{{
		Role:    inference.RoleUser,
		Content: []inference.ContentPart{{Kind: inference.ContentText, Text: strings.Repeat("Ünïcödé façade naïveté ", 40)}},
	}}
	estimator := tokenize.NewEstimator()
	withFact := estimator.CountMessages(tokenize.Hint{Tokenizer: "gpt", Model: "gpt-4-turbo"}, messages)
	withoutFact := estimator.CountMessages(tokenize.Hint{Model: "gpt-4-turbo"}, messages)
	require.NotEqual(t, withFact, withoutFact, "the prompt must count differently under the two codecs")

	for _, test := range []struct {
		name     string
		fact     starmapcatalogs.Tokenizer
		expected int
	}{
		{"fact present", starmapcatalogs.TokenizerGPT, withFact},
		{"fact absent", "", withoutFact},
	} {
		t.Run(test.name, func(t *testing.T) {
			inner := &evidenceStream{
				snapshot: tokenizerTestSnapshot(t, test.fact),
				model:    routeID,
				events: []inference.StreamEvent{{
					Kind: inference.StreamDelta, Model: routeID, ModelUsed: routeID,
					Deltas: []inference.ChoiceDelta{{Role: inference.RoleAssistant, Text: "ok", FinishReason: "stop"}},
				}},
			}
			events := drainStream(t, newUsageNormalizingStream(inner, messages, estimator))
			require.Len(t, events, 2)
			require.NotNil(t, events[1].Usage)
			require.True(t, events[1].Usage.Estimated)
			require.Equal(t, test.expected, events[1].Usage.InputTokens)
		})
	}
}

type tokenizerCatalogSource struct {
	state starmap.CatalogState
}

func (s tokenizerCatalogSource) CurrentCatalogState() starmap.CatalogState { return s.state }

func tokenizerTestSnapshot(t *testing.T, tokenizer starmapcatalogs.Tokenizer) *runtimecatalog.RoutableSnapshot {
	t.Helper()
	builder := starmapcatalogs.NewEmpty()
	require.NoError(t, builder.SetAuthor(starmapcatalogs.Author{ID: "author", Name: "Author"}))
	metadata := &starmapcatalogs.ModelMetadata{}
	if tokenizer != "" {
		metadata.Architecture = &starmapcatalogs.ModelArchitecture{Tokenizer: tokenizer}
	}
	text := []starmapcatalogs.ModelModality{starmapcatalogs.ModelModalityText}
	features := &starmapcatalogs.ModelFeatures{Modalities: starmapcatalogs.ModelModalities{Input: text, Output: text}}
	require.NoError(t, builder.SetAuthorModel("author", starmapcatalogs.Model{
		ID: "model", Name: "Model", Metadata: metadata, Features: features,
		Authors: []starmapcatalogs.Author{{ID: "author", Name: "Author"}},
	}))
	require.NoError(t, builder.SetProvider(starmapcatalogs.Provider{
		ID: "provider", Name: "Provider",
		Inference: &starmapcatalogs.ProviderInference{
			BaseURL: "https://provider.test",
			Endpoints: []starmapcatalogs.ProviderInferenceEndpoint{{
				Operation: starmapcatalogs.ProviderOperationChatCompletions, Type: starmapcatalogs.EndpointTypeOpenAI, Path: "/chat",
			}},
		},
		Models: map[string]*starmapcatalogs.Model{"gpt-4-turbo": {
			ID: "gpt-4-turbo", ModelRef: "author/model", Name: "Provider model",
			Status: starmapcatalogs.ModelStatusActive, Metadata: metadata, Features: features,
			Pricing: &starmapcatalogs.ModelPricing{
				Currency: starmapcatalogs.ModelPricingCurrencyUSD,
				Tokens: &starmapcatalogs.ModelTokenPricing{
					Input:  &starmapcatalogs.ModelTokenCost{Per1M: 1},
					Output: &starmapcatalogs.ModelTokenCost{Per1M: 2},
				},
			},
		}},
	}))
	catalog, err := builder.Build()
	require.NoError(t, err)
	plane, err := runtimecatalog.Open(tokenizerCatalogSource{state: starmap.CatalogState{
		Catalog: catalog, GenerationID: "generation-tokenizer", Sequence: 1,
		GeneratedAt: time.Date(2026, 8, 3, 12, 0, 0, 0, time.UTC),
	}})
	require.NoError(t, err)
	require.NoError(t, plane.SetAdapter(runtimecatalog.AdapterAvailability{
		ProviderID: "provider", Registered: true,
		Operations:    []starmapcatalogs.ProviderOperation{starmapcatalogs.ProviderOperationChatCompletions},
		EndpointTypes: []starmapcatalogs.EndpointType{starmapcatalogs.EndpointTypeOpenAI},
	}))
	return plane.Current()
}
