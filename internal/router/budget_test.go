package router

import (
	"math"
	"testing"

	"github.com/agentstation/starmap/pkg/catalogs"
	"github.com/agentstation/starport/internal/execution"
	"github.com/agentstation/starport/internal/failure"
	"github.com/agentstation/starport/internal/limits/admission"
	"github.com/agentstation/starport/internal/limits/reservation"
	"github.com/agentstation/starport/internal/providers/connectors"
	"github.com/stretchr/testify/require"
)

func TestDeclaredChatTokenBounds(t *testing.T) {
	unknown := &catalogs.ModelLimits{InputTokens: 100, OutputTokens: 50}
	unknown.SetUnknown(catalogs.ModelLimitOutputTokens)
	for _, test := range []struct {
		name        string
		limits      *catalogs.ModelLimits
		count, want int64
	}{
		{"separate-limits", &catalogs.ModelLimits{InputTokens: 100, OutputTokens: 50}, 1, 150},
		{"context-fallback", &catalogs.ModelLimits{ContextWindow: 100, OutputTokens: 50}, 1, 150},
		{"multiple-candidates", &catalogs.ModelLimits{InputTokens: 100, OutputTokens: 50}, 3, 450},
		{"missing", nil, 1, 0},
		{"missing-input", &catalogs.ModelLimits{OutputTokens: 50}, 1, 0},
		{"unknown-output", unknown, 1, 0},
		{"zero-candidates", &catalogs.ModelLimits{InputTokens: 100, OutputTokens: 50}, 0, 0},
		{"sum-overflow", &catalogs.ModelLimits{InputTokens: math.MaxInt64, OutputTokens: 1}, 1, 0},
		{"product-overflow", &catalogs.ModelLimits{InputTokens: math.MaxInt64 / 2, OutputTokens: 1}, 2, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			bound, err := declaredChatTokenBound(test.limits, test.count)
			if test.want == 0 {
				require.ErrorIs(t, err, admission.ErrBoundUnknown)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, test.want, bound)
		})
	}
}

func TestSpendOutputBoundCapsProviderOutput(t *testing.T) {
	refused := &catalogs.ModelFeatures{}
	refused.SetSupport(catalogs.ModelFeatureMaxTokens, false)
	unknown := &catalogs.ModelFeatures{}
	unknown.SetSupportUnknown(catalogs.ModelFeatureMaxTokens)
	for _, test := range []struct {
		name      string
		features  *catalogs.ModelFeatures
		requested *int
		held      int64
		sent      int
		err       error
	}{
		{"absent takes offering limit", nil, nil, 50, 50, nil},
		{"lower keeps caller limit", nil, new(20), 20, 20, nil},
		{"equal keeps caller limit", nil, new(50), 50, 50, nil},
		{"above offering limit", nil, new(51), 0, 51, errOutputAboveLimit},
		{"non-positive caller limit", nil, new(0), 0, 0, admission.ErrBoundUnknown},
		{"catalog says no max_tokens", refused, nil, 0, 0, admission.ErrBoundUnknown},
		{"unknown max_tokens support", unknown, nil, 50, 50, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := &connectors.ChatRequest{MaxTokens: test.requested}
			held, err := spendOutputBound(test.features, &catalogs.ModelLimits{InputTokens: 100, OutputTokens: 50}, request)
			require.ErrorIs(t, err, test.err)
			require.Equal(t, test.held, held)
			if test.err != nil && test.requested == nil {
				require.Nil(t, request.MaxTokens, "a refused candidate keeps the caller request")
				return
			}
			require.Equal(t, test.sent, *request.MaxTokens)
		})
	}
	require.ErrorIs(t, errOutputAboveLimit, admission.ErrBoundUnknown)
}

// Each case is the admission refusal of each planned candidate, in plan order.
// The executor returns the refusal of the last candidate it tries.
func TestChatBoundRefusalsSkipCandidatesAndKeepTheOutputLimitRefusal(t *testing.T) {
	aboveLimit, unbounded, exhausted := budgetFailure(errOutputAboveLimit), budgetFailure(admission.ErrBoundUnknown), budgetFailure(reservation.ErrExhausted)
	skip, stop := execution.AttemptActionFallbackRoute, execution.AttemptActionStop
	for _, test := range []struct {
		name      string
		refusals  []*failure.Failure
		actions   []execution.AttemptAction
		last      *failure.Failure
		lastKind  failure.Kind
		lastCause error
	}{
		// A later candidate with a larger output limit can serve the request.
		{"above limit is skipped", []*failure.Failure{aboveLimit}, []execution.AttemptAction{skip}, aboveLimit, failure.Validation, errOutputAboveLimit},
		{"above limit then unbounded", []*failure.Failure{aboveLimit, unbounded}, []execution.AttemptAction{skip, skip}, aboveLimit, failure.Validation, errOutputAboveLimit},
		{"unbounded then above limit", []*failure.Failure{unbounded, aboveLimit}, []execution.AttemptAction{skip, skip}, aboveLimit, failure.Validation, errOutputAboveLimit},
		{"unbounded only", []*failure.Failure{unbounded, unbounded}, []execution.AttemptAction{skip, skip}, unbounded, failure.GatewayUnavailable, admission.ErrBoundUnknown},
		{"other refusal still stops", []*failure.Failure{aboveLimit, exhausted}, []execution.AttemptAction{skip, stop}, exhausted, failure.Quota, reservation.ErrExhausted},
	} {
		t.Run(test.name, func(t *testing.T) {
			var refusals chatBoundRefusals
			var last *failure.Failure
			for i, refusal := range test.refusals {
				var action execution.AttemptAction
				last, action = refusals.refuse(refusal)
				require.Equal(t, test.actions[i], action, "candidate %d", i)
			}
			require.Same(t, test.last, last)
			require.Equal(t, test.lastKind, last.Kind())
			require.ErrorIs(t, last, test.lastCause)
		})
	}
}

func TestTextChatBillingScopeRejectsExtraChargeSurfaces(t *testing.T) {
	for _, test := range []struct {
		name    string
		request connectors.ChatRequest
		valid   bool
	}{
		{"text", connectors.ChatRequest{Messages: []connectors.Message{{Role: "user", Content: "hello"}}}, true},
		{"text parts", connectors.ChatRequest{Messages: []connectors.Message{{Content: []connectors.ContentPart{{Type: "text", Text: "hello"}}}}}, true},
		{"image", connectors.ChatRequest{Messages: []connectors.Message{{Content: []connectors.ContentPart{{Type: "image_url"}}}}}, false},
		{"provider extension", connectors.ChatRequest{ProviderOptions: map[string]any{"service_tier": "priority"}}, false},
		{"audio", connectors.ChatRequest{Modalities: []string{"audio"}}, false},
		{"hosted tool", connectors.ChatRequest{Tools: []connectors.Tool{{Type: "web_search"}}}, false},
		{"unknown content", connectors.ChatRequest{Messages: []connectors.Message{{Content: map[string]any{"type": "image_url"}}}}, false},
	} {
		t.Run(test.name, func(t *testing.T) { require.Equal(t, test.valid, textChatBillingScope(&test.request)) })
	}
}

func TestBudgetRequestIdentity(t *testing.T) {
	const supplied = "logical-request"
	require.Zero(t, testing.AllocsPerRun(1000, func() {
		if budgetRequestID(supplied) != supplied {
			panic("request identity changed")
		}
	}))
	first, second := budgetRequestID(""), budgetRequestID("")
	require.NotEmpty(t, first)
	require.NotEmpty(t, second)
	require.NotEqual(t, first, second)
}
