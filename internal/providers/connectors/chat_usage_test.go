package connectors

import (
	"encoding/json/v2"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestChatReportedUsageDoesNotRequireContentConversion(t *testing.T) {
	var missing *ChatResponse
	require.Nil(t, missing.ReportedUsage())
	require.Nil(t, (&ChatResponse{}).ReportedUsage())
	require.NotNil(t, (&ChatResponse{usageReported: true}).ReportedUsage())
	response := &ChatResponse{Usage: Usage{PromptTokens: 8, CompletionTokens: 3, TotalTokens: 11},
		Choices: []Choice{{Message: Message{Role: RoleAssistant, Content: make(chan int)}}}}
	_, err := ChatResponseToInference(response, "provider/model")
	require.Error(t, err)
	usage := response.ReportedUsage()
	require.NotNil(t, usage)
	require.Equal(t, 11, usage.TotalTokens)
	usage.TotalTokens = 1
	require.Equal(t, 11, response.Usage.TotalTokens)
	response.Usage.PromptTokensDetails = &PromptTokensDetails{CachedTokens: 4}
	response.Usage.CompletionTokensDetails = &CompletionTokensDetails{ReasoningTokens: 2}
	retained := response.ReportedUsage()
	response.Usage.PromptTokensDetails.CachedTokens = 99
	response.Usage.CompletionTokensDetails.ReasoningTokens = 99
	require.Equal(t, 4, retained.PromptTokensDetails.CachedTokens)
	require.Equal(t, 2, retained.CompletionTokensDetails.ReasoningTokens)
}

func TestReportedUsageBreakdownPresence(t *testing.T) {
	for _, test := range []struct {
		body  string
		known bool
	}{
		{`{}`, false}, {`{"prompt_tokens_details":{},"completion_tokens_details":{}}`, false},
		{`{"prompt_tokens_details":{"cached_tokens":null},"completion_tokens_details":{"reasoning_tokens":null}}`, false},
		{`{"prompt_tokens_details":{"cached_tokens":0},"completion_tokens_details":{"reasoning_tokens":0}}`, true},
	} {
		t.Run(test.body, func(t *testing.T) {
			var u Usage
			require.NoError(t, json.Unmarshal([]byte(test.body), &u))
			_, cached := u.PromptTokensDetails.ReportedCachedTokens()
			_, reasoning := u.CompletionTokensDetails.ReportedReasoningTokens()
			require.Equal(t, test.known, cached)
			require.Equal(t, test.known, reasoning)
			encoded, err := json.Marshal(u)
			require.NoError(t, err)
			var roundTrip Usage
			require.NoError(t, json.Unmarshal(encoded, &roundTrip))
			_, cached = roundTrip.PromptTokensDetails.ReportedCachedTokens()
			_, reasoning = roundTrip.CompletionTokensDetails.ReportedReasoningTokens()
			require.Equal(t, test.known, cached)
			require.Equal(t, test.known, reasoning)
		})
	}
}

// TestUsageReadsTheProviderReportedCostExactly holds the decode of the
// OpenAI-compatible `usage.estimated_cost` field. The value is a decimal in
// USD. The decode keeps its exact digits and rounds upward once to a whole
// nano-USD, as the settlement arithmetic does. A value that is not a
// non-negative decimal in range leaves the cost absent and the token counts
// decoded, because the figure is audit data and never fails a request.
func TestUsageReadsTheProviderReportedCostExactly(t *testing.T) {
	for _, test := range []struct {
		cost    string
		nanoUSD int64
		known   bool
	}{
		{cost: `0.0003475`, nanoUSD: 347500, known: true},
		{cost: `3.475e-4`, nanoUSD: 347500, known: true},
		{cost: `0.0000001234567891`, nanoUSD: 124, known: true},
		{cost: `0`, nanoUSD: 0, known: true},
		{cost: `-0.0003475`},
		{cost: `"0.0003475"`},
		{cost: `"abc"`},
		{cost: `{}`},
		{cost: `null`},
		{cost: `1e30`},
	} {
		t.Run(test.cost, func(t *testing.T) {
			usage := `{"prompt_tokens":1000,"completion_tokens":200,"total_tokens":1200,"estimated_cost":` + test.cost + `}`

			var response ChatResponse
			require.NoError(t, json.Unmarshal([]byte(`{"id":"chatcmpl-cost","choices":[{"message":{"role":"assistant","content":"ok"}}],"usage":`+usage+`}`), &response))
			converted, err := ChatResponseToInference(&response, "provider/model")
			require.NoError(t, err)

			var chunk ChatStreamChunk
			require.NoError(t, json.Unmarshal([]byte(`{"id":"chatcmpl-cost","choices":[],"usage":`+usage+`}`), &chunk))
			events, err := StreamEventsToInference(&chunk, "provider/model")
			require.NoError(t, err)
			require.Len(t, events, 1)
			require.NotNil(t, events[0].Usage)

			for _, measured := range []struct {
				nanoUSD int64
				known   bool
				total   int
			}{
				{converted.Usage.ReportedCostNanoUSD, converted.Usage.ReportedCostKnown, converted.Usage.TotalTokens},
				{events[0].Usage.ReportedCostNanoUSD, events[0].Usage.ReportedCostKnown, events[0].Usage.TotalTokens},
			} {
				require.Equal(t, test.known, measured.known)
				require.Equal(t, test.nanoUSD, measured.nanoUSD)
				require.Equal(t, 1200, measured.total)
			}
		})
	}
}

// TestUsageNeverWritesTheProviderReportedCost holds the audit boundary. The
// reported cost reaches the usage record, but a usage report that Starport
// writes back to a caller does not carry it.
func TestUsageNeverWritesTheProviderReportedCost(t *testing.T) {
	var usage Usage
	require.NoError(t, json.Unmarshal([]byte(`{"prompt_tokens":1000,"completion_tokens":200,"total_tokens":1200,"estimated_cost":0.0003475}`), &usage))
	require.True(t, usage.ReportedCostKnown)

	encoded, err := json.Marshal(usage)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "estimated_cost")
	require.NotContains(t, string(encoded), "347500")
}
