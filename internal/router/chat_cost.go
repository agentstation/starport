package router

import (
	"errors"
	"math"
	"time"

	"github.com/agentstation/starmap/pkg/catalogs"

	runtimecatalog "github.com/agentstation/starport/internal/catalog"
	"github.com/agentstation/starport/internal/limits/reservation"
	"github.com/agentstation/starport/internal/providers/connectors"
	"github.com/agentstation/starport/internal/routing"
)

// ChatCostGap names why a served chat attempt has no catalog cost.
type ChatCostGap string

const (
	// ChatCostUnpriced means that the billing contract of the offering does
	// not price the attempt. The causes are no text_chat contract, a request
	// outside its scope, a declared class without a rate, or a measured class
	// outside the contract.
	ChatCostUnpriced ChatCostGap = "unpriced"
	// ChatCostUnmeasured means the provider did not report a count that a
	// declared billing class needs.
	ChatCostUnmeasured ChatCostGap = "unmeasured"
	// ChatCostInvalidUsage means the provider's token totals disagree.
	ChatCostInvalidUsage ChatCostGap = "invalid_usage"
)

// ChatCost is the catalog cost of the attempt that answered a chat. Admission
// holds and settlement charges with the same arithmetic, so a usage record
// never prices a chat a second way. A nil NanoUSD is an unknown cost, and Gap
// gives the reason. The zero value is an unpriced attempt.
type ChatCost struct {
	NanoUSD *int64
	Gap     ChatCostGap
}

var (
	errChatUsageUnmeasured = errors.New("provider usage omits a count that a declared billing class needs")
	errChatUsageUnpriced   = errors.New("provider usage measures a class that the billing contract does not price")
)

// chatPricing is the billing contract and valuation that price one chat
// attempt. The router resolves it once, before dispatch. The spend hold and
// the attempt cost both read it.
type chatPricing struct {
	billing   *catalogs.TextChatBilling
	valuation reservation.Valuation
	known     bool
}

// textChatValuation is the only function that values a chat request against
// the catalog. A request outside the text_chat billing scope gets no value.
func textChatValuation(offering catalogs.ProviderOffering, request *connectors.ChatRequest, at time.Time) (chatPricing, error) {
	if request == nil || !textChatBillingScope(request) {
		return chatPricing{}, reservation.ErrValuation
	}
	valuation, err := runtimecatalog.TextChatValuation(offering, at)
	if err != nil {
		return chatPricing{}, err
	}
	return chatPricing{billing: offering.Billing.TextChat, valuation: valuation, known: true}, nil
}

// resolveChatPricing reads the offering of a bound route from the snapshot
// that planned it and values the prepared request against it.
func resolveChatPricing(snapshot *runtimecatalog.RoutableSnapshot, route routing.Route, request *connectors.ChatRequest, at time.Time) chatPricing {
	offering, ok := chatRouteOffering(snapshot, route)
	if !ok {
		return chatPricing{}
	}
	pricing, err := textChatValuation(offering, request, at)
	if err != nil {
		return chatPricing{}
	}
	return pricing
}

func chatRouteOffering(snapshot *runtimecatalog.RoutableSnapshot, route routing.Route) (catalogs.ProviderOffering, bool) {
	if snapshot == nil || snapshot.GenerationID() != route.CatalogGenerationID {
		return catalogs.ProviderOffering{}, false
	}
	offering, err := snapshot.Offering(runtimecatalog.Route{
		ProviderID:      catalogs.ProviderID(route.ProviderID),
		ProviderModelID: catalogs.ProviderModelID(route.ProviderModelID),
	})
	if err != nil {
		return catalogs.ProviderOffering{}, false
	}
	return offering, true
}

// cost values the provider's usage report for the attempt that answered.
func (p chatPricing) cost(usage *connectors.Usage) ChatCost {
	if !p.known {
		return ChatCost{Gap: ChatCostUnpriced}
	}
	if usage == nil || !usage.HasReportedTotals() {
		return ChatCost{Gap: ChatCostUnmeasured}
	}
	if !consistentChatTotals(usage) {
		return ChatCost{Gap: ChatCostInvalidUsage}
	}
	quantities, err := textChatQuantities(p.billing, usage)
	switch {
	case errors.Is(err, errChatUsageUnmeasured):
		return ChatCost{Gap: ChatCostUnmeasured}
	case err != nil:
		return ChatCost{Gap: ChatCostUnpriced}
	}
	nanoUSD, err := p.valuation.NanoUSD(quantities)
	if err != nil {
		return ChatCost{Gap: ChatCostUnpriced}
	}
	return ChatCost{NanoUSD: &nanoUSD}
}

// consistentChatTotals accepts only non-negative totals whose sum is exact.
func consistentChatTotals(usage *connectors.Usage) bool {
	return usage.PromptTokens >= 0 && usage.CompletionTokens >= 0 && usage.TotalTokens >= 0 &&
		usage.PromptTokens <= math.MaxInt-usage.CompletionTokens &&
		usage.TotalTokens == usage.PromptTokens+usage.CompletionTokens
}
