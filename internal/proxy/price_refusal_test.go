package proxy

import (
	"context"
	"slices"
	"testing"

	"github.com/agentstation/starmap"
	"github.com/stretchr/testify/require"

	runtimecatalog "github.com/agentstation/starport/internal/catalog"
	"github.com/agentstation/starport/internal/inference"
	"github.com/agentstation/starport/internal/providers/connectors"
	routepkg "github.com/agentstation/starport/internal/router"
)

// servingRuntimeLease is the embedded catalog with a connector for every
// provider, so the real planner judges routes on catalog facts and request
// policy rather than refusing each one as unavailable.
type servingRuntimeLease struct {
	*cacheRuntimeLease
	connector connectors.Connector
}

func (l *servingRuntimeLease) Get(string) connectors.Connector { return l.connector }

// plannedRouting returns the real model router and a context that carries a
// lease over the embedded catalog with the OpenAI adapter registered. Planning
// runs for real; nothing reaches a provider unless a plan admits the request.
func plannedRouting(t *testing.T) (routepkg.ModelRouter, context.Context) {
	t.Helper()
	client, err := starmap.New()
	require.NoError(t, err)
	plane, err := runtimecatalog.Open(client)
	require.NoError(t, err)
	offerings, err := client.Catalog().ProviderOfferings("openai")
	require.NoError(t, err)
	adapter := runtimecatalog.AdapterAvailability{ProviderID: "openai", Registered: true}
	for _, offering := range offerings {
		for _, operation := range offering.Service.Operations {
			if !slices.Contains(adapter.Operations, operation) {
				adapter.Operations = append(adapter.Operations, operation)
			}
		}
		for _, endpoint := range offering.Endpoints {
			if !slices.Contains(adapter.EndpointTypes, endpoint.Type) {
				adapter.EndpointTypes = append(adapter.EndpointTypes, endpoint.Type)
			}
		}
	}
	require.NoError(t, plane.SetAdapter(adapter))
	lease := &servingRuntimeLease{
		cacheRuntimeLease: &cacheRuntimeLease{snapshot: plane.Current()},
		connector:         connectors.NewMockConnector(connectors.ProviderConfig{BaseURL: "http://mock"}),
	}
	return routepkg.New(nil), connectors.ContextWithRuntimeLease(context.Background(), lease)
}

// pricedOutRequest asks for a catalogued model under a prompt cap that no
// offering of it meets.
func pricedOutRequest() *ChatCompletionRequest {
	return &ChatCompletionRequest{
		AccountID: "account-a",
		Request: inference.ChatRequest{
			Model: "openai/gpt-4o",
			Messages: []inference.Message{{
				Role:    inference.RoleUser,
				Content: []inference.ContentPart{{Kind: inference.ContentText, Text: "Hello"}},
			}},
		},
		Provider: &ProviderPreferences{MaxPromptPricePer1M: 0.000001},
	}
}

// TestPriceCapRefusalNamesTheCap holds the answer a caller gets when the
// max_price cap alone refuses every route. The request never succeeds on
// retry, so it is a caller error that names the cap, not the 503 "no models
// available" that tells the caller to try again.
func TestPriceCapRefusalNamesTheCap(t *testing.T) {
	router, ctx := plannedRouting(t)
	service := &proxy{router: router}

	_, err := service.ProcessChatCompletion(ctx, pricedOutRequest())
	var validation *ValidationError
	require.ErrorAs(t, err, &validation)
	require.Equal(t, fieldProviderMaxPrice, validation.Field)
	require.Contains(t, validation.Message, "price cap")
	require.NotContains(t, validation.Message, "openai/",
		"the refusal named an offering the caller may not see")

	streaming := pricedOutRequest()
	streaming.Request.Stream = true
	_, err = service.ProcessChatCompletionStream(ctx, streaming)
	require.ErrorAs(t, err, &validation)
	require.Equal(t, fieldProviderMaxPrice, validation.Field)
}

// freeVariantRequest asks for the ":free" variant of a catalogued model that
// no zero-price offering serves.
func freeVariantRequest() *ChatCompletionRequest {
	request := pricedOutRequest()
	request.Request.Model = "openai/gpt-4o:free"
	request.Provider = nil
	return request
}

// TestFreeVariantRefusalNamesTheModel holds the answer a caller gets when the
// ":free" variant alone refuses every route. The request never succeeds on
// retry, so it is a caller error that names the model the caller asked for,
// not the 503 "no models available" that tells the caller to try again.
func TestFreeVariantRefusalNamesTheModel(t *testing.T) {
	router, ctx := plannedRouting(t)
	service := &proxy{router: router}

	_, err := service.ProcessChatCompletion(ctx, freeVariantRequest())
	var validation *ValidationError
	require.ErrorAs(t, err, &validation)
	require.Equal(t, fieldModel, validation.Field)
	require.Contains(t, validation.Message, ":free")
	require.NotContains(t, validation.Message, "openai/",
		"the refusal named an offering the caller may not see")

	streaming := freeVariantRequest()
	streaming.Request.Stream = true
	_, err = service.ProcessChatCompletionStream(ctx, streaming)
	require.ErrorAs(t, err, &validation)
	require.Equal(t, fieldModel, validation.Field)
}

// countingRecognizer is the real router with a recognizer that counts the
// paid reads it is asked for.
type countingRecognizer struct {
	routepkg.ModelRouter
	calls int
}

func (r *countingRecognizer) RouteDocumentRecognition(
	context.Context,
	*routepkg.RecognitionRequest,
) (*routepkg.RecognitionResponse, error) {
	r.calls++
	return &routepkg.RecognitionResponse{Response: inference.RecognitionResponse{
		Pages: []inference.RecognizedPage{{Number: 1, Text: "INVOICE 4471"}},
	}}, nil
}

// TestARefusedChatRouteRunsNoRecognition holds the order of a parsed chat: the
// route is admitted before the parser pays for a read. A request the planner
// refuses would otherwise be charged for a document no model receives.
func TestARefusedChatRouteRunsNoRecognition(t *testing.T) {
	planned, ctx := plannedRouting(t)
	recognizer := &countingRecognizer{ModelRouter: planned}
	service := &proxy{router: recognizer}

	refused := func() *ChatCompletionRequest {
		request := parsedRequest(t, "scanned.pdf", inference.ParserEngineRecognition)
		request.Provider = &ProviderPreferences{MaxPromptPricePer1M: 0.000001}
		return request
	}

	_, err := service.ProcessChatCompletion(ctx, refused())
	var validation *ValidationError
	require.ErrorAs(t, err, &validation)
	require.Zero(t, recognizer.calls, "a refused completion paid for recognition")

	streaming := refused()
	streaming.Request.Stream = true
	_, err = service.ProcessChatCompletionStream(ctx, streaming)
	require.ErrorAs(t, err, &validation)
	require.Zero(t, recognizer.calls, "a refused stream paid for recognition")
}
