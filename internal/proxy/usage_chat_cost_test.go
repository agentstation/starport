package proxy

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/agentstation/starmap"
	starmapcatalogs "github.com/agentstation/starmap/pkg/catalogs"
	"github.com/stretchr/testify/require"

	runtimecatalog "github.com/agentstation/starport/internal/catalog"
	"github.com/agentstation/starport/internal/providers/connectors"
	routepkg "github.com/agentstation/starport/internal/router"
	"github.com/agentstation/starport/internal/usage"
)

// chatCostCatalogSource serves one fixed catalog generation.
type chatCostCatalogSource struct{ state starmap.CatalogState }

func (s chatCostCatalogSource) CurrentCatalogState() starmap.CatalogState { return s.state }

// textChatContract is the catalog contract of the cost tests. It bills input
// and cache reads on the prompt side, output on the completion side, and a
// fee for each request.
func textChatContract() (*starmapcatalogs.ModelBilling, *starmapcatalogs.ModelPricing) {
	fee := 0.0001
	billing := &starmapcatalogs.ModelBilling{TextChat: &starmapcatalogs.TextChatBilling{
		Input:         []starmapcatalogs.TokenBillingClass{starmapcatalogs.TokenBillingInput, starmapcatalogs.TokenBillingCacheRead},
		Output:        []starmapcatalogs.TokenBillingClass{starmapcatalogs.TokenBillingOutput},
		RequestCharge: new(true),
	}}
	pricing := &starmapcatalogs.ModelPricing{
		Currency: starmapcatalogs.ModelPricingCurrencyUSD,
		Tokens: &starmapcatalogs.ModelTokenPricing{
			Input:     &starmapcatalogs.ModelTokenCost{Per1M: 0.15},
			CacheRead: &starmapcatalogs.ModelTokenCost{Per1M: 0.075},
			Output:    &starmapcatalogs.ModelTokenCost{Per1M: 0.6},
		},
		Operations: &starmapcatalogs.ModelOperationPricing{Request: &fee},
	}
	return billing, pricing
}

// chatCostRouting returns the real model router and a context that leases a
// one-offering catalog with the given contract. The connector answers every
// attempt, so the cost on the record comes from the router's real path.
func chatCostRouting(t *testing.T, billing *starmapcatalogs.ModelBilling, pricing *starmapcatalogs.ModelPricing, connector connectors.Connector) (routepkg.ModelRouter, context.Context) {
	t.Helper()
	builder := starmapcatalogs.NewEmpty()
	require.NoError(t, builder.SetAuthor(starmapcatalogs.Author{ID: "author", Name: "Author"}))
	features := &starmapcatalogs.ModelFeatures{Modalities: starmapcatalogs.ModelModalities{
		Input:  []starmapcatalogs.ModelModality{starmapcatalogs.ModelModalityText},
		Output: []starmapcatalogs.ModelModality{starmapcatalogs.ModelModalityText},
	}}
	metadata := &starmapcatalogs.ModelMetadata{Tags: []starmapcatalogs.ModelTag{starmapcatalogs.ModelTagChat}}
	require.NoError(t, builder.SetAuthorModel("author", starmapcatalogs.Model{
		ID: "chat", Name: "Chat model", Authors: []starmapcatalogs.Author{{ID: "author", Name: "Author"}},
		Features: features, Metadata: metadata,
	}))
	require.NoError(t, builder.SetProvider(starmapcatalogs.Provider{
		ID: "acme", Name: "Acme",
		Inference: &starmapcatalogs.ProviderInference{
			BaseURL: "https://provider.test/v1",
			Endpoints: []starmapcatalogs.ProviderInferenceEndpoint{{
				Operation: starmapcatalogs.ProviderOperationChatCompletions,
				Type:      starmapcatalogs.EndpointTypeOpenAI,
				Path:      "/chat/completions",
			}},
		},
		Models: map[string]*starmapcatalogs.Model{"opaque-chat": {
			ID: "opaque-chat", ModelRef: "author/chat", Name: "Acme chat",
			Status: starmapcatalogs.ModelStatusActive, Features: features, Metadata: metadata,
			Billing: billing, Pricing: pricing,
			Limits: &starmapcatalogs.ModelLimits{ContextWindow: 128000, OutputTokens: 4096},
		}},
	}))
	catalog, err := builder.Build()
	require.NoError(t, err)
	plane, err := runtimecatalog.Open(chatCostCatalogSource{state: starmap.CatalogState{
		Catalog: catalog, GenerationID: "chat-cost-test", Sequence: 1,
		GeneratedAt: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC),
	}})
	require.NoError(t, err)
	require.NoError(t, plane.SetAdapter(runtimecatalog.AdapterAvailability{
		ProviderID: "acme", Registered: true,
		Operations:    []starmapcatalogs.ProviderOperation{starmapcatalogs.ProviderOperationChatCompletions},
		EndpointTypes: []starmapcatalogs.EndpointType{starmapcatalogs.EndpointTypeOpenAI},
	}))
	require.Len(t, plane.Current().RoutesForProvider("acme"), 1)
	lease := &servingRuntimeLease{
		cacheRuntimeLease: &cacheRuntimeLease{snapshot: plane.Current()},
		connector:         connector,
	}
	return routepkg.New(nil), connectors.ContextWithRuntimeLease(context.Background(), lease)
}

// meteredConnector answers each chat with one fixed provider usage report.
type meteredConnector struct{ usage connectors.Usage }

func (c *meteredConnector) Chat(_ context.Context, req *connectors.ChatRequest) (*connectors.ChatResponse, error) {
	return &connectors.ChatResponse{
		ID: "chatcmpl-cost", Object: "chat.completion", Created: 1, Model: req.Model,
		Choices: []connectors.Choice{{Message: connectors.Message{Role: "assistant", Content: "ok"}, FinishReason: "stop"}},
		Usage:   c.usage.Copy(),
	}, nil
}

func (c *meteredConnector) ChatStream(_ context.Context, req *connectors.ChatRequest) (connectors.ChatStream, error) {
	usage := c.usage.Copy()
	return &meteredStream{chunks: []connectors.ChatStreamChunk{
		{ID: "chatcmpl-cost", Object: "chat.completion.chunk", Model: req.Model,
			Choices: []connectors.StreamChoice{{Delta: connectors.MessageDelta{Role: "assistant", Content: "ok"}}}},
		{ID: "chatcmpl-cost", Object: "chat.completion.chunk", Model: req.Model,
			Choices: []connectors.StreamChoice{{FinishReason: "stop"}}},
		{ID: "chatcmpl-cost", Object: "chat.completion.chunk", Model: req.Model, Usage: &usage},
	}}, nil
}

func (*meteredConnector) Embeddings(context.Context, *connectors.EmbeddingsRequest) (*connectors.EmbeddingsResponse, error) {
	return nil, io.ErrUnexpectedEOF
}
func (*meteredConnector) Name() string { return "acme" }
func (*meteredConnector) Close() error { return nil }

// meteredStream is a provider stream that reaches its documented end.
type meteredStream struct {
	chunks   []connectors.ChatStreamChunk
	position int
}

func (s *meteredStream) Recv() (*connectors.ChatStreamChunk, error) {
	if s.position >= len(s.chunks) {
		return nil, io.EOF
	}
	chunk := s.chunks[s.position]
	s.position++
	return &chunk, nil
}
func (*meteredStream) Close() error               { return nil }
func (s *meteredStream) CompletionObserved() bool { return s.position >= len(s.chunks) }

// cachedPromptUsage is 1000 prompt tokens, 300 of them read from the
// provider cache, and 200 completion tokens.
func cachedPromptUsage() connectors.Usage {
	return connectors.Usage{
		PromptTokens: 1000, CompletionTokens: 200, TotalTokens: 1200,
		PromptTokensDetails: &connectors.PromptTokensDetails{CachedTokens: 300},
	}
}

func chatCostRequest() *ChatCompletionRequest {
	request := usageChatRequest()
	request.Request.Model = "author/chat"
	return request
}

// recordChatCost sends one chat through the usage recorder and returns the
// record it wrote.
func recordChatCost(t *testing.T, router routepkg.ModelRouter, ctx context.Context, stream bool) usage.Record {
	t.Helper()
	repository := &recordingUsageRepository{}
	capture := NewUsageCapture(repository)
	service := capture.Wrap(&proxy{router: router})
	request := chatCostRequest()
	if stream {
		request.Request.Stream = true
		response, err := service.ProcessChatCompletionStream(ctx, request)
		require.NoError(t, err)
		for {
			_, err := response.Read()
			if err == io.EOF {
				break
			}
			require.NoError(t, err)
		}
		require.NoError(t, response.Close())
	} else {
		_, err := service.ProcessChatCompletion(ctx, request)
		require.NoError(t, err)
	}
	capture.Flush()
	records := repository.all()
	require.Len(t, records, 1)
	require.NoError(t, records[0].Validate())
	return records[0]
}

// TestChatUsageCostIsTheSettlementValuation holds the one cost engine. The
// usage record prices a chat with the catalog billing contract that admission
// and settlement use. The worked value uses rates per million tokens. The
// rate is 0.15 for 700 input tokens, 0.075 for 300 cache reads, and 0.6 for
// 200 output tokens. A request fee of 0.0001 adds to them. The sum in nanoUSD
// is 105000 + 22500 + 120000 + 100000.
func TestChatUsageCostIsTheSettlementValuation(t *testing.T) {
	for name, stream := range map[string]bool{"completion": false, "stream": true} {
		t.Run(name, func(t *testing.T) {
			billing, pricing := textChatContract()
			router, ctx := chatCostRouting(t, billing, pricing, &meteredConnector{usage: cachedPromptUsage()})

			record := recordChatCost(t, router, ctx, stream)

			require.NotNil(t, record.Cost)
			require.Equal(t, int64(347500), record.Cost.NanoUSD)
			require.Equal(t, "USD", record.Cost.Currency)
			require.Empty(t, record.CostUnavailableReason)
		})
	}
}

// TestChatUsageCostNeedsTheBillingContract holds the owner rule that Starport
// has no local price default. A price list alone does not say which token
// classes the provider bills. Thus the cost is unknown, not a guess.
func TestChatUsageCostNeedsTheBillingContract(t *testing.T) {
	for _, test := range []struct {
		name    string
		change  func(*starmapcatalogs.ModelBilling, *starmapcatalogs.ModelPricing) *starmapcatalogs.ModelBilling
		measure connectors.Usage
	}{
		{
			name: "prices without billing",
			change: func(*starmapcatalogs.ModelBilling, *starmapcatalogs.ModelPricing) *starmapcatalogs.ModelBilling {
				return nil
			},
			measure: cachedPromptUsage(),
		},
		{
			name: "declared cache read without a cache read rate",
			change: func(billing *starmapcatalogs.ModelBilling, pricing *starmapcatalogs.ModelPricing) *starmapcatalogs.ModelBilling {
				pricing.Tokens.CacheRead = nil
				return billing
			},
			measure: cachedPromptUsage(),
		},
		{
			// The input rate is not a cache-write rate. A contract that names
			// no cache-write class cannot price the cache writes it reports.
			name: "cache writes without a cache write class",
			change: func(billing *starmapcatalogs.ModelBilling, _ *starmapcatalogs.ModelPricing) *starmapcatalogs.ModelBilling {
				billing.TextChat.Input = []starmapcatalogs.TokenBillingClass{starmapcatalogs.TokenBillingInput}
				return billing
			},
			measure: connectors.Usage{
				PromptTokens: 1000, CompletionTokens: 200, TotalTokens: 1200, CacheWriteTokens: 100,
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			billing, pricing := textChatContract()
			billing = test.change(billing, pricing)
			router, ctx := chatCostRouting(t, billing, pricing, &meteredConnector{usage: test.measure})

			record := recordChatCost(t, router, ctx, false)

			require.Nil(t, record.Cost)
			require.Equal(t, usage.CostReasonNoPricing, record.CostUnavailableReason)
		})
	}
}

var _ connectors.StreamCompletion = (*meteredStream)(nil)

// TestAnUnfinishedChatStreamIsUnmeasured holds the stream rule. The client
// reads the usage event and leaves before the provider stream ends. Thus the
// provider did not confirm the count. The cost is unknown because the count
// is not complete, not because the offering has no price.
func TestAnUnfinishedChatStreamIsUnmeasured(t *testing.T) {
	billing, pricing := textChatContract()
	router, ctx := chatCostRouting(t, billing, pricing, &meteredConnector{usage: cachedPromptUsage()})
	repository := &recordingUsageRepository{}
	capture := NewUsageCapture(repository)
	service := capture.Wrap(&proxy{router: router})
	request := chatCostRequest()
	request.Request.Stream = true

	response, err := service.ProcessChatCompletionStream(ctx, request)
	require.NoError(t, err)
	for {
		event, err := response.Read()
		require.NoError(t, err)
		if event.Usage != nil {
			break
		}
	}
	require.NoError(t, response.Close())
	capture.Flush()

	records := repository.all()
	require.Len(t, records, 1)
	require.EqualValues(t, 1000, records[0].Tokens.Input)
	require.Nil(t, records[0].Cost)
	require.Equal(t, usage.CostReasonNoUsage, records[0].CostUnavailableReason)
}

// TestAnOpenChatStreamIsUnmeasured holds the cost that the router states while
// a priced stream is open. The offering has a price, but the count is not
// complete yet. Thus the router reports ChatCostUnmeasured, not ChatCostUnpriced.
func TestAnOpenChatStreamIsUnmeasured(t *testing.T) {
	billing, pricing := textChatContract()
	router, ctx := chatCostRouting(t, billing, pricing, &meteredConnector{usage: cachedPromptUsage()})
	request := chatCostRequest()
	request.Request.Stream = true

	stream, err := (&proxy{router: router}).ProcessChatCompletionStream(ctx, request)
	require.NoError(t, err)
	t.Cleanup(func() { _ = stream.Close() })
	evidence := findStreamEvidence(stream)
	require.NotNil(t, evidence)

	cost := evidence.ChatCost()
	require.Nil(t, cost.NanoUSD)
	require.Equal(t, routepkg.ChatCostUnmeasured, cost.Gap)
}
