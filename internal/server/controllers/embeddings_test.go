package controllers

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5/middleware"

	"github.com/agentstation/starport/internal/apikey"
	"github.com/agentstation/starport/internal/catalog/view"
	"github.com/agentstation/starport/internal/inference"
	"github.com/agentstation/starport/internal/jobs"
	"github.com/agentstation/starport/internal/proxy"
	"github.com/agentstation/starport/internal/server/requestctx"
	"github.com/stretchr/testify/require"
)

type mockEmbeddings struct {
	unsupportedOperations
	response    *proxy.EmbeddingsResponse
	err         error
	lastRequest *proxy.EmbeddingsRequest
}

func (m *mockEmbeddings) ProcessChatCompletion(context.Context, *proxy.ChatCompletionRequest) (*proxy.ChatCompletionResponse, error) {
	return nil, errors.New("not implemented")
}

func (m *mockEmbeddings) ProcessChatCompletionStream(context.Context, *proxy.ChatCompletionRequest) (proxy.ChatCompletionStreamResponse, error) {
	return nil, errors.New("not implemented")
}

func (m *mockEmbeddings) GetLogo(context.Context, view.LogoKind, string) ([]byte, error) {
	return nil, &proxy.ProviderError{Code: "not_found", Message: "Logo not found"}
}

func (m *mockEmbeddings) ProcessEmbeddings(_ context.Context, request *proxy.EmbeddingsRequest) (*proxy.EmbeddingsResponse, error) {
	m.lastRequest = request
	return m.response, m.err
}

func (m *mockEmbeddings) ListModels(context.Context) (*proxy.ModelsResponse, error) {
	return nil, errors.New("not implemented")
}

func (m *mockEmbeddings) ListProviders(context.Context) (*proxy.ProvidersResponse, error) {
	return nil, errors.New("not implemented")
}

func (m *mockEmbeddings) ListAuthors(context.Context) (*proxy.AuthorsResponse, error) {
	return nil, errors.New("not implemented")
}

func (m *mockEmbeddings) GetAuthor(context.Context, string) (*proxy.AuthorInfo, error) {
	return nil, errors.New("not implemented")
}

func (m *mockEmbeddings) GetModelEndpoints(context.Context, string) (*proxy.ModelEndpointsResponse, error) {
	return nil, errors.New("not implemented")
}

func TestEmbeddingsControllerOpenAIContract(t *testing.T) {
	service := &mockEmbeddings{response: &proxy.EmbeddingsResponse{
		Response: inference.EmbeddingResponse{
			Model: "openai/text-embedding-3-small",
			Data:  []inference.Embedding{{Index: 0, Vector: []float32{0.1, 0.2}}},
			Usage: inference.Usage{InputTokens: 2, TotalTokens: 2},
		},
		CacheStatus: proxy.CacheStatusHit,
	}}
	controller := NewEmbeddingsController(service)
	request := httptest.NewRequest(http.MethodPost, "/v1/embeddings", bytes.NewBufferString(
		`{"model":"openai/text-embedding-3-small","input":"hello"}`,
	))
	ctx := requestctx.WithAPIKey(request.Context(), "test-key")
	ctx = requestctx.WithAPIKeyModel(ctx, &apikey.APIKey{AllowedModels: []string{"openai/text-embedding-3-small"}})
	ctx = context.WithValue(ctx, middleware.RequestIDKey, "request-1")
	request = request.WithContext(ctx)
	recorder := httptest.NewRecorder()

	controller.Create(recorder, request)

	require.Equal(t, http.StatusOK, recorder.Code)
	require.Equal(t, "HIT", recorder.Header().Get("X-Cache"))
	var response map[string]any
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	require.Equal(t, "list", response["object"])
	require.Equal(t, "openai/text-embedding-3-small", service.lastRequest.Request.Model)
	require.Equal(t, []string{"hello"}, service.lastRequest.Request.Input.Texts)
	require.Equal(t, "test-key", service.lastRequest.APIKey)
	require.Equal(t, []string{"openai/text-embedding-3-small"}, service.lastRequest.APIKeyConfig.AllowedModels)
	require.Equal(t, "request-1", service.lastRequest.RequestID)
	require.Equal(t, string(ProtocolOpenAI), service.lastRequest.Protocol)
}

func TestEmbeddingsControllerOpenRouterContract(t *testing.T) {
	service := &mockEmbeddings{response: &proxy.EmbeddingsResponse{Response: inference.EmbeddingResponse{
		Model: "openai/text-embedding-3-small",
		Data:  []inference.Embedding{{Index: 0, Vector: []float32{0.1}}},
	}}}
	controller := NewOpenRouterEmbeddingsController(service)
	request := httptest.NewRequest(http.MethodPost, "/api/v1/embeddings", bytes.NewBufferString(
		`{"model":"openai/text-embedding-3-small","input":[[1,2,3]]}`,
	))
	recorder := httptest.NewRecorder()

	controller.Create(recorder, request)

	require.Equal(t, http.StatusOK, recorder.Code)
	require.Contains(t, recorder.Body.String(), `"provider":"openai"`)
	require.Equal(t, [][]int{{1, 2, 3}}, service.lastRequest.Request.Input.TokenIDs)
}

func TestEmbeddingsControllerRejectsInvalidJSONInSelectedDialect(t *testing.T) {
	controller := NewOpenRouterEmbeddingsController(&mockEmbeddings{})
	recorder := httptest.NewRecorder()
	controller.Create(recorder, httptest.NewRequest(http.MethodPost, "/api/v1/embeddings", bytes.NewBufferString(`{"unknown":true}`)))

	require.Equal(t, http.StatusBadRequest, recorder.Code)
	var response map[string]any
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	errorValue := response["error"].(map[string]any)
	require.Equal(t, float64(http.StatusBadRequest), errorValue["code"])
}

// TestEmbeddingsControllerEncodesBase64AtTheBoundary proves a base64 caller
// gets string vectors from a cached float response on both families, and a
// float caller keeps the float array.
func TestEmbeddingsControllerEncodesBase64AtTheBoundary(t *testing.T) {
	vector := []float32{0.25, -1.5}
	for _, test := range []struct {
		name    string
		path    string
		factory func(proxy.Proxy) *EmbeddingsController
	}{
		{"openai", "/v1/embeddings", NewEmbeddingsController},
		{"openrouter", "/api/v1/embeddings", NewOpenRouterEmbeddingsController},
	} {
		for _, format := range []string{"base64", "float"} {
			t.Run(test.name+" "+format, func(t *testing.T) {
				service := &mockEmbeddings{response: &proxy.EmbeddingsResponse{
					Response: inference.EmbeddingResponse{
						Model: "openai/text-embedding-3-small",
						Data:  []inference.Embedding{{Index: 0, Vector: vector}},
					},
					CacheStatus: proxy.CacheStatusHit,
				}}
				recorder := httptest.NewRecorder()
				test.factory(service).Create(recorder, httptest.NewRequest(http.MethodPost, test.path, bytes.NewBufferString(
					`{"model":"openai/text-embedding-3-small","input":"hello","encoding_format":"`+format+`"}`,
				)))

				require.Equal(t, http.StatusOK, recorder.Code)
				require.Equal(t, "HIT", recorder.Header().Get("X-Cache"))
				require.Equal(t, vector, embeddingVectors(t, recorder.Body.Bytes(), format)[0])
			})
		}
	}
}

type embeddingBatchProxy struct {
	proxy.Proxy
}

func (embeddingBatchProxy) ProcessEmbeddings(context.Context, *proxy.EmbeddingsRequest) (*proxy.EmbeddingsResponse, error) {
	return &proxy.EmbeddingsResponse{Response: inference.EmbeddingResponse{
		Model: "openai/text-embedding-3-small",
		Data:  []inference.Embedding{{Index: 0, Vector: []float32{0.25, -1.5}}},
	}}, nil
}

func TestBatchEmbeddingLineEncodesTheRequestedFormat(t *testing.T) {
	key := &apikey.APIKey{ID: "key", AccountID: "account", Active: true}
	ctx := requestctx.WithAPIKeyModel(t.Context(), key)
	for _, format := range []string{"base64", "float"} {
		t.Run(format, func(t *testing.T) {
			runner := &batchLineRunner{
				service: embeddingBatchProxy{}, governor: currentBatchGovernor{current: ctx},
				endpoint: "/v1/embeddings", batchID: "batch-test",
			}
			line, failed := runner.RunLine(t.Context(), jobs.BatchLine{Number: 1, RequestID: "line-request"}, []byte(
				`{"custom_id":"line-1","method":"POST","url":"/v1/embeddings","body":`+
					`{"model":"openai/text-embedding-3-small","input":"hello","encoding_format":"`+format+`"}}`))
			require.False(t, failed, string(line))

			var output struct {
				Response struct {
					Body json.RawMessage `json:"body"`
				} `json:"response"`
			}
			require.NoError(t, json.Unmarshal(line, &output))
			require.Equal(t, []float32{0.25, -1.5}, embeddingVectors(t, output.Response.Body, format)[0])
		})
	}
}

// embeddingVectors reads the data vectors of an embeddings response body. A
// base64 body must carry strings in the OpenAI little-endian float32 form,
// and a float body must carry arrays.
func embeddingVectors(t *testing.T, body []byte, format string) [][]float32 {
	t.Helper()
	var wire struct {
		Data []struct {
			Embedding json.RawMessage `json:"embedding"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(body, &wire))
	vectors := make([][]float32, len(wire.Data))
	for i, item := range wire.Data {
		if format != inference.EmbeddingEncodingBase64 {
			require.NoError(t, json.Unmarshal(item.Embedding, &vectors[i]), "a float body carries an array")
			continue
		}
		var encoded string
		require.NoError(t, json.Unmarshal(item.Embedding, &encoded), "a base64 body carries a string")
		raw, err := base64.StdEncoding.DecodeString(encoded)
		require.NoError(t, err)
		require.Zero(t, len(raw)%4)
		vectors[i] = make([]float32, len(raw)/4)
		for j := range vectors[i] {
			vectors[i][j] = math.Float32frombits(binary.LittleEndian.Uint32(raw[4*j:]))
		}
	}
	return vectors
}
