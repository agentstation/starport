package app

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/agentstation/starport/internal/limits"
	"github.com/agentstation/starport/internal/usage"
	"github.com/stretchr/testify/require"
)

// A provider can state its own charge in usage.estimated_cost. Starport keeps
// that figure in the usage record for an operator to audit, and no caller ever
// receives it: not in a completion body, not in a stream chunk, not in a header.
func TestNoCallerReceivesTheProviderReportedCost(t *testing.T) {
	const reportedNanoUSD = `"provider_reported_cost":{"nano_usd":777000,"currency":"USD"}`
	reportedForms := []string{"estimated_cost", "0.000777", "777000", "ReportedCost", "provider_reported"}
	fixture := newPerformanceFixtureWithAdmission(t, 0, nil, true,
		&limits.Limits{Spend: &limits.Budget{Limit: 1_000_000_000, Interval: limits.IntervalDay}},
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			request, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(request), `"stream":true`) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"id":"cost-fixture","object":"chat.completion","model":"gpt-4o-mini","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":8,"completion_tokens":3,"total_tokens":11,"estimated_cost":0.000777}}`)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			for _, chunk := range []string{
				`{"id":"cost-fixture","object":"chat.completion.chunk","model":"gpt-4o-mini","choices":[{"index":0,"delta":{"role":"assistant","content":"hello"},"finish_reason":null}]}`,
				`{"id":"cost-fixture","object":"chat.completion.chunk","model":"gpt-4o-mini","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
				`{"id":"cost-fixture","object":"chat.completion.chunk","model":"gpt-4o-mini","choices":[],"usage":{"prompt_tokens":8,"completion_tokens":3,"total_tokens":11,"estimated_cost":0.000777}}`,
				`[DONE]`,
			} {
				_, _ = io.WriteString(w, "data: "+chunk+"\n\n")
			}
		}))

	for _, route := range []string{"/v1/chat/completions", "/api/v1/chat/completions"} {
		for _, stream := range []bool{false, true} {
			name := route + "/completion"
			body := `{"model":"openai/gpt-4o-mini","max_tokens":32,"messages":[{"role":"user","content":"Hello"}]}`
			if stream {
				name = route + "/stream"
				body = `{"model":"openai/gpt-4o-mini","max_tokens":32,"stream":true,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":"Hello"}]}`
			}
			t.Run(name, func(t *testing.T) {
				before := storedUsageWithReportedCost(t, fixture, reportedNanoUSD)
				request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, fixture.gateway.URL+route, strings.NewReader(body))
				require.NoError(t, err)
				request.Header.Set("Authorization", "Bearer "+performanceGatewayKey)
				request.Header.Set("Content-Type", "application/json")
				response, err := fixture.client.Do(request)
				require.NoError(t, err)
				defer response.Body.Close()
				received, err := io.ReadAll(response.Body)
				require.NoError(t, err)
				require.Equal(t, http.StatusOK, response.StatusCode, string(received))
				require.Contains(t, string(received), `"usage"`, "the caller receives the usage that carries no provider charge")

				require.Eventually(t, func() bool {
					return storedUsageWithReportedCost(t, fixture, reportedNanoUSD) == before+1
				}, 10*time.Second, 10*time.Millisecond, "the usage record keeps the provider-reported cost")
				for _, form := range reportedForms {
					require.NotContains(t, string(received), form)
					for header, values := range response.Header {
						require.NotContains(t, header, form)
						for _, value := range values {
							require.NotContains(t, value, form, header)
						}
					}
				}
			})
		}
	}
}

func storedUsageWithReportedCost(t *testing.T, fixture *performanceFixture, reported string) int {
	t.Helper()
	keys, err := fixture.application.store.ScanWithPrefix(t.Context(), usage.StoragePrefix, 100)
	require.NoError(t, err)
	count := 0
	for _, key := range keys {
		data, err := fixture.application.store.Get(t.Context(), key)
		require.NoError(t, err)
		if strings.Contains(string(data), reported) {
			count++
		}
	}
	return count
}
