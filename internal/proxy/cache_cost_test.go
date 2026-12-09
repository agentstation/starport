package proxy

import (
	"context"
	"testing"
	"time"

	"github.com/agentstation/starmap/pkg/catalogs"
	"github.com/agentstation/utc"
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

// cacheContract declares and prices input, cache reads, cache writes, and
// output for the synthetic offering acme/opaque-chat.
func cacheContract() (*catalogs.ModelBilling, *catalogs.ModelPricing) {
	billing := &catalogs.ModelBilling{TextChat: &catalogs.TextChatBilling{
		Input:         []catalogs.TokenBillingClass{catalogs.TokenBillingInput, catalogs.TokenBillingCacheRead, catalogs.TokenBillingCacheWrite},
		Output:        []catalogs.TokenBillingClass{catalogs.TokenBillingOutput},
		RequestCharge: new(false),
	}}
	pricing := &catalogs.ModelPricing{
		Currency: catalogs.ModelPricingCurrencyUSD,
		Tokens: &catalogs.ModelTokenPricing{
			Input:      &catalogs.ModelTokenCost{Per1M: 3},
			CacheRead:  &catalogs.ModelTokenCost{Per1M: 0.3},
			CacheWrite: &catalogs.ModelTokenCost{Per1M: 3.75},
			Output:     &catalogs.ModelTokenCost{Per1M: 15},
		},
	}
	return billing, pricing
}

// cacheContractRouter answers every chat from the synthetic offering that
// carries the given contract.
func cacheContractRouter(t *testing.T, billing *catalogs.ModelBilling, pricing *catalogs.ModelPricing) *cacheUsageRouter {
	t.Helper()
	snapshot := chatCostSnapshot(t, billing, pricing)
	return &cacheUsageRouter{
		capturingRouter: &capturingRouter{}, snapshot: snapshot,
		routeID: snapshot.RoutesForProvider("acme")[0].ID(),
	}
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
// counts the provider reported, at the rates of the text_chat valuation. The
// read cost was always zero and the write cost priced every prompt token as a
// cache write, so a caller who reused a cached prefix read a cost that did not
// happen.
func TestCacheCostPricesMeasuredCacheUse(t *testing.T) {
	billing, pricing := cacheContract()
	router := cacheContractRouter(t, billing, pricing)
	service := &proxy{router: router}

	// 800 cached tokens at 0.3 USD and 150 written tokens at 3.75 USD for each
	// million tokens.
	router.usage = connectors.Usage{
		PromptTokens: 1000, CompletionTokens: 10, TotalTokens: 1010,
		PromptTokensDetails: &connectors.PromptTokensDetails{CachedTokens: 800},
		CacheWriteTokens:    150,
	}
	response, err := service.ProcessChatCompletion(t.Context(), cacheMarkedRequest())
	require.NoError(t, err)
	require.Equal(t, &CacheCost{
		ReadNanoUSD: new(int64(240_000)), WriteNanoUSD: new(int64(562_500)), TotalNanoUSD: new(int64(802_500)),
	}, response.CacheCost)

	// A provider that reports no cache write count leaves the write cost and
	// the total unknown. The read cost it measured stays.
	router.usage = connectors.Usage{
		PromptTokens: 1000, CompletionTokens: 10, TotalTokens: 1010,
		PromptTokensDetails: &connectors.PromptTokensDetails{CachedTokens: 800},
	}
	response, err = service.ProcessChatCompletion(t.Context(), cacheMarkedRequest())
	require.NoError(t, err)
	require.Equal(t, &CacheCost{ReadNanoUSD: new(int64(240_000))}, response.CacheCost)

	// A provider that reports neither count leaves no cache cost to state.
	router.usage = connectors.Usage{PromptTokens: 1000, CompletionTokens: 10, TotalTokens: 1010}
	response, err = service.ProcessChatCompletion(t.Context(), cacheMarkedRequest())
	require.NoError(t, err)
	require.Nil(t, response.CacheCost)
}

// TestACacheCostRoundsOneTime holds the cache cost arithmetic. Eleven cached
// tokens at 0.0375 USD for each million cost exactly 412.5 nanoUSD, and one
// written token at 0.0125 USD for each million costs exactly 12.5 nanoUSD.
// Each part rounds upward to 413 and 13. The total is one valuation of both
// parts, so it is exactly 425, not the sum of the rounded parts.
func TestACacheCostRoundsOneTime(t *testing.T) {
	billing, pricing := cacheContract()
	pricing.Tokens.CacheRead = &catalogs.ModelTokenCost{Per1M: 0.0375}
	pricing.Tokens.CacheWrite = &catalogs.ModelTokenCost{Per1M: 0.0125}
	router := cacheContractRouter(t, billing, pricing)
	router.usage = connectors.Usage{
		PromptTokens: 20, CompletionTokens: 1, TotalTokens: 21,
		PromptTokensDetails: &connectors.PromptTokensDetails{CachedTokens: 11},
		CacheWriteTokens:    1,
	}
	response, err := (&proxy{router: router}).ProcessChatCompletion(t.Context(), cacheMarkedRequest())
	require.NoError(t, err)
	require.Equal(t, &CacheCost{
		ReadNanoUSD: new(int64(413)), WriteNanoUSD: new(int64(13)), TotalNanoUSD: new(int64(425)),
	}, response.CacheCost)
}

// TestOfferingPriceHasNoFallback holds the owner rule for cache writes. The
// contract declares no cache_write class, so the cache writes the provider
// reports have no rate. The input rate and the catalog cache_write price that
// the contract does not name are not used. The read cost stays.
func TestOfferingPriceHasNoFallback(t *testing.T) {
	billing, pricing := cacheContract()
	billing.TextChat.Input = []catalogs.TokenBillingClass{catalogs.TokenBillingInput, catalogs.TokenBillingCacheRead}
	router := cacheContractRouter(t, billing, pricing)
	router.usage = connectors.Usage{
		PromptTokens: 1000, CompletionTokens: 10, TotalTokens: 1010,
		PromptTokensDetails: &connectors.PromptTokensDetails{CachedTokens: 800},
		CacheWriteTokens:    150,
	}
	response, err := (&proxy{router: router}).ProcessChatCompletion(t.Context(), cacheMarkedRequest())
	require.NoError(t, err)
	require.Equal(t, &CacheCost{ReadNanoUSD: new(int64(240_000))}, response.CacheCost)
}

// TestACacheCostNeedsAFlatUSDPrice holds the cache cost headers to the
// valuation that prices the turn. A price in another currency, a tiered price,
// or a price that is not effective yet is not a USD rate for this turn, so the
// cache cost is unknown and no header reports it.
func TestACacheCostNeedsAFlatUSDPrice(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*catalogs.ModelPricing)
	}{
		{"another currency", func(pricing *catalogs.ModelPricing) { pricing.Currency = "EUR" }},
		{"a tiered price", func(pricing *catalogs.ModelPricing) {
			pricing.Tiers = []catalogs.ModelPricingTier{{Type: catalogs.ModelPricingTierTypeContext, Size: 100, Tokens: &catalogs.ModelTokenPricing{CacheRead: &catalogs.ModelTokenCost{Per1M: 0.6}}}}
		}},
		{"a price that is not effective yet", func(pricing *catalogs.ModelPricing) {
			pricing.EffectiveFrom = new(utc.New(time.Now().Add(24 * time.Hour)))
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			billing, pricing := cacheContract()
			test.change(pricing)
			router := cacheContractRouter(t, billing, pricing)
			router.usage = connectors.Usage{
				PromptTokens: 1000, CompletionTokens: 10, TotalTokens: 1010,
				PromptTokensDetails: &connectors.PromptTokensDetails{CachedTokens: 800},
				CacheWriteTokens:    150,
			}
			response, err := (&proxy{router: router}).ProcessChatCompletion(t.Context(), cacheMarkedRequest())
			require.NoError(t, err)
			require.Nil(t, response.CacheCost)
		})
	}
}
