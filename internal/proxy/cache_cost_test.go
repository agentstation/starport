package proxy

import (
	"context"
	"testing"

	"github.com/agentstation/starmap"
	"github.com/agentstation/starmap/pkg/catalogs"
	"github.com/stretchr/testify/require"

	runtimecatalog "github.com/agentstation/starport/internal/catalog"
	"github.com/agentstation/starport/internal/inference"
	"github.com/agentstation/starport/internal/providers/connectors"
	routepkg "github.com/agentstation/starport/internal/router"
)

// cacheUsageRouter answers a chat route with one usage report from the
// offering it names, the way the real router returns the route evidence.
type cacheUsageRouter struct {
	*capturingRouter
	snapshot *runtimecatalog.RoutableSnapshot
	routeID  string
	usage    connectors.Usage
}

func (r *cacheUsageRouter) RouteWithFallback(ctx context.Context, req *routepkg.Request) (*routepkg.Response, error) {
	response, err := r.capturingRouter.RouteWithFallback(ctx, req)
	if err != nil {
		return nil, err
	}
	response.Usage = r.usage
	response.ModelUsed = r.routeID
	response.CatalogSnapshot = r.snapshot
	return response, nil
}

// cacheReadAndWritePricedRoute registers the first embedded offering that
// caches prompts and states a positive cache read price and a cache write
// price, and returns its route and both prices for one token.
func cacheReadAndWritePricedRoute(t *testing.T) (*runtimecatalog.RoutableSnapshot, string, float64, float64) {
	t.Helper()
	client, err := starmap.New()
	require.NoError(t, err)
	plane, err := runtimecatalog.Open(client)
	require.NoError(t, err)
	source := client.Catalog()
	for _, provider := range source.Providers().List() {
		offerings, err := source.ProviderOfferings(provider.ID)
		if err != nil {
			continue
		}
		for _, offering := range offerings {
			if offering.Pricing == nil || offering.Pricing.Tokens == nil ||
				offering.Service.PromptCache == nil || !*offering.Service.PromptCache ||
				!offering.Supports(catalogs.ProviderOperationChatCompletions) || len(offering.Endpoints) == 0 {
				continue
			}
			tokens := offering.Pricing.Tokens
			readRate, readKnown := modelTokenPrice(tokens.CacheRead)
			writeRate, writeKnown := modelTokenPrice(tokens.CacheWrite)
			if !readKnown || !writeKnown || readRate <= 0 {
				continue
			}
			types := make([]catalogs.EndpointType, 0, len(offering.Endpoints))
			for _, endpoint := range offering.Endpoints {
				types = append(types, endpoint.Type)
			}
			require.NoError(t, plane.SetAdapter(runtimecatalog.AdapterAvailability{
				ProviderID: provider.ID, Registered: true,
				Operations: offering.Service.Operations, EndpointTypes: types,
			}))
			routeID := string(provider.ID) + "/" + string(offering.ProviderModelID)
			return plane.Current(), routeID, writeRate, readRate
		}
	}
	t.Fatal("Starmap embedded catalog has no offering with cache read and write prices")
	return nil, "", 0, 0
}

func cacheMarkedRequest() *ChatCompletionRequest {
	return &ChatCompletionRequest{Request: inference.ChatRequest{
		Model: "openai/gpt-4o",
		Messages: []inference.Message{{
			Role: inference.RoleUser,
			Content: []inference.ContentPart{{
				Kind: inference.ContentText, Text: "hello", CacheControl: "ephemeral",
			}},
		}},
	}}
}

// TestCacheCostPricesMeasuredCacheUse holds the cache cost headers to the
// counts the provider reported. The read cost was always zero and the write
// cost priced every prompt token as a cache write, so a caller who reused a
// cached prefix read a cost that did not happen.
func TestCacheCostPricesMeasuredCacheUse(t *testing.T) {
	snapshot, routeID, writeRate, readRate := cacheReadAndWritePricedRoute(t)
	router := &cacheUsageRouter{capturingRouter: &capturingRouter{}, snapshot: snapshot, routeID: routeID}
	service := &proxy{router: router}

	router.usage = connectors.Usage{
		PromptTokens: 1000, CompletionTokens: 10, TotalTokens: 1010,
		PromptTokensDetails: &connectors.PromptTokensDetails{CachedTokens: 800},
		CacheWriteTokens:    150,
	}
	response, err := service.ProcessChatCompletion(t.Context(), cacheMarkedRequest())
	require.NoError(t, err)
	require.NotNil(t, response.CacheCost)
	require.NotNil(t, response.CacheCost.ReadTokens)
	require.InDelta(t, 800*readRate, *response.CacheCost.ReadTokens, 1e-12)
	require.Positive(t, *response.CacheCost.ReadTokens)
	require.NotNil(t, response.CacheCost.WriteTokens)
	require.InDelta(t, 150*writeRate, *response.CacheCost.WriteTokens, 1e-12)
	require.NotNil(t, response.CacheCost.TotalCost)
	require.InDelta(t, 800*readRate+150*writeRate, *response.CacheCost.TotalCost, 1e-12)

	// A provider that reports no cache write count leaves the write cost and
	// the total unknown. The read cost it measured stays.
	router.usage = connectors.Usage{
		PromptTokens: 1000, CompletionTokens: 10, TotalTokens: 1010,
		PromptTokensDetails: &connectors.PromptTokensDetails{CachedTokens: 800},
	}
	response, err = service.ProcessChatCompletion(t.Context(), cacheMarkedRequest())
	require.NoError(t, err)
	require.NotNil(t, response.CacheCost)
	require.NotNil(t, response.CacheCost.ReadTokens)
	require.Nil(t, response.CacheCost.WriteTokens)
	require.Nil(t, response.CacheCost.TotalCost)

	// A provider that reports neither count leaves no cache cost to state.
	router.usage = connectors.Usage{PromptTokens: 1000, CompletionTokens: 10, TotalTokens: 1010}
	response, err = service.ProcessChatCompletion(t.Context(), cacheMarkedRequest())
	require.NoError(t, err)
	require.Nil(t, response.CacheCost)
}
