package catalog

import (
	"crypto/rand"
	"strings"
	"time"

	"github.com/agentstation/starmap"
	"github.com/agentstation/starmap/pkg/catalogs"
	"github.com/agentstation/starport/internal/routing"
)

// Route is one immutable, generation-bound provider offering identity.
type Route struct {
	CatalogGenerationID string
	DefinitionID        catalogs.ModelDefinitionID
	ProviderID          catalogs.ProviderID
	ProviderModelID     catalogs.ProviderModelID
	Operations          []catalogs.ProviderOperation
	Endpoints           []catalogs.ProviderOfferingEndpoint
	PromptCache         *bool
}

// ID returns Starport's provider-scoped route ID.
func (r Route) ID() string {
	return string(r.ProviderID) + "/" + string(r.ProviderModelID)
}

// Key returns the exact Starmap provider offering identity.
func (r Route) Key() catalogs.OfferingKey {
	return catalogs.OfferingKey{
		ProviderID:      r.ProviderID,
		ProviderModelID: r.ProviderModelID,
	}
}

// Supports reports whether the catalog offering and compiled adapter both
// support the operation.
func (r Route) Supports(operation catalogs.ProviderOperation) bool {
	for _, supported := range r.Operations {
		if supported == operation {
			return true
		}
	}
	return false
}

// Endpoint returns the exact Starmap endpoint for a supported operation.
func (r Route) Endpoint(operation catalogs.ProviderOperation) (catalogs.ProviderOfferingEndpoint, bool) {
	for _, endpoint := range r.Endpoints {
		if endpoint.Operation == operation {
			return endpoint, true
		}
	}
	return catalogs.ProviderOfferingEndpoint{}, false
}

// SupportsPromptCache reports exact offering support. Unknown is not support.
func (r Route) SupportsPromptCache() bool {
	return r.PromptCache != nil && *r.PromptCache
}

// RouteExclusion names the derivation filter that kept one catalog offering out
// of the routable set. It is the route planner's own vocabulary. A caller that
// reports operator state maps it into its own reason words.
type RouteExclusion string

// Route exclusions are a closed set, ordered the way the derivation applies
// them. An offering carries the first exclusion that rejected it.
const (
	// RouteExclusionNone marks an offering that planning kept.
	RouteExclusionNone RouteExclusion = ""
	// RouteExclusionAdapterNotReady reports that the provider has no adapter
	// able to carry a request, so none of its offerings can be reached.
	RouteExclusionAdapterNotReady RouteExclusion = "adapter_not_ready"
	// RouteExclusionCatalogRetired reports a retired offering lifecycle.
	RouteExclusionCatalogRetired RouteExclusion = "catalog_retired"
	// RouteExclusionCatalogUnavailable reports catalog-declared unavailability.
	RouteExclusionCatalogUnavailable RouteExclusion = "catalog_unavailable"
	// RouteExclusionOfferingUnavailable reports that the availability owner
	// currently withholds this offering.
	RouteExclusionOfferingUnavailable RouteExclusion = "offering_unavailable"
	// RouteExclusionOperationUnsupported reports that the offering and the
	// adapter share no operation with a usable endpoint. The offering exists in
	// the catalog and is healthy, and no request can reach it.
	RouteExclusionOperationUnsupported RouteExclusion = "operation_unsupported"
	// RouteExclusionOperationUnpriced reports that every operation the offering
	// and the adapter share is one the gateway cannot bill. It is a separate
	// verdict from operation_unsupported because the fix is a catalog price,
	// not a compiled adapter.
	RouteExclusionOperationUnpriced RouteExclusion = "operation_unpriced"
)

// OfferingRoutability is the planning verdict for one exact catalog offering.
// The verdict set is total: every offering in the generation carries one, so a
// caller can tell an advertised offering apart from a reachable one.
type OfferingRoutability struct {
	ProviderID      catalogs.ProviderID
	ProviderModelID catalogs.ProviderModelID
	Routable        bool
	Exclusion       RouteExclusion
}

// RoutableSnapshot projects one Starmap generation and one runtime availability
// revision into an immutable route set.
type RoutableSnapshot struct {
	discoveryCacheIdentity string
	catalog                *catalogs.Catalog
	generationID           string
	payloadChecksum        string
	generatedAt            time.Time
	catalogSequence        uint64
	authorityHead          catalogs.CatalogAuthorityHead
	permission             catalogAttemptPermission
	availabilityRevision   uint64
	discoveryIndex         []discoveryEntry
	catalogNames           map[string]struct{}
	routesByID             map[string]int
	routesByDefinition     map[catalogs.ModelDefinitionID][]int
	routesByProvider       map[catalogs.ProviderID][]int
	routableDefinitions    []catalogs.ModelDefinitionID
	planningCandidates     []routing.Candidate
	planningByModel        map[string][]int
	routes                 []Route
	routability            []OfferingRoutability
}

func newRoutableSnapshot(
	state starmap.CatalogState,
	availabilityRevision uint64,
	routes []Route,
	routability []OfferingRoutability,
) (*RoutableSnapshot, error) {
	index, err := buildDiscoveryIndex(state.Catalog)
	if err != nil {
		return nil, err
	}
	snapshot := &RoutableSnapshot{
		discoveryCacheIdentity: rand.Text(),
		catalog:                state.Catalog,
		discoveryIndex:         index,
		generationID:           state.GenerationID,
		payloadChecksum:        state.PayloadChecksum,
		generatedAt:            state.GeneratedAt,
		catalogSequence:        state.Sequence,
		authorityHead:          state.AuthorityHead,
		availabilityRevision:   availabilityRevision,
		routes:                 cloneRoutes(routes),
		routability:            append([]OfferingRoutability(nil), routability...),
	}
	snapshot.buildRouteIndexes()
	snapshot.buildPlanningCandidates()
	return snapshot, nil
}

// OfferingRoutability returns the planning verdict for every offering in the
// generation, routable or not, sorted by provider and provider model ID.
func (s *RoutableSnapshot) OfferingRoutability() []OfferingRoutability {
	if s == nil {
		return nil
	}
	return append([]OfferingRoutability(nil), s.routability...)
}

// GenerationID returns the Starmap generation used to derive this snapshot.
func (s *RoutableSnapshot) GenerationID() string {
	if s == nil {
		return ""
	}
	return s.generationID
}

// PayloadChecksum returns the checksum bound to the Starmap generation.
func (s *RoutableSnapshot) PayloadChecksum() string {
	if s == nil {
		return ""
	}
	return s.payloadChecksum
}

// AuthorityHead returns the authority head bound to this catalog.
// This read does not grant permission.
func (s *RoutableSnapshot) AuthorityHead() catalogs.CatalogAuthorityHead {
	if s == nil {
		return catalogs.CatalogAuthorityHead{}
	}
	return s.authorityHead
}

// GeneratedAt returns the Starmap generation timestamp.
func (s *RoutableSnapshot) GeneratedAt() time.Time {
	if s == nil {
		return time.Time{}
	}
	return s.generatedAt
}

// CatalogSequence returns the source's monotonic generation sequence.
func (s *RoutableSnapshot) CatalogSequence() uint64 {
	if s == nil {
		return 0
	}
	return s.catalogSequence
}

// AvailabilityRevision returns the runtime availability revision.
func (s *RoutableSnapshot) AvailabilityRevision() uint64 {
	if s == nil {
		return 0
	}
	return s.availabilityRevision
}

// Catalog returns the retained immutable Starmap catalog. Starmap guarantees
// that published catalogs are safe to share and retain across goroutines.
func (s *RoutableSnapshot) Catalog() *catalogs.Catalog {
	if s == nil {
		return nil
	}
	return s.catalog
}

// Routes returns a caller-owned copy of the routable offering identities.
func (s *RoutableSnapshot) Routes() []Route {
	if s == nil {
		return nil
	}
	return cloneRoutes(s.routes)
}

// RoutesForProvider returns routable offerings for one provider in stable order.
func (s *RoutableSnapshot) RoutesForProvider(providerID catalogs.ProviderID) []Route {
	if s == nil {
		return nil
	}
	return s.copyIndexedRoutes(s.routesByProvider[providerID])
}

// RoutesForDefinition returns routable offerings for one canonical model.
func (s *RoutableSnapshot) RoutesForDefinition(definitionID catalogs.ModelDefinitionID) []Route {
	if s == nil {
		return nil
	}
	return s.copyIndexedRoutes(s.routesByDefinition[definitionID])
}

// Definitions returns caller-owned Starmap definitions that have a routable offering.
func (s *RoutableSnapshot) Definitions() []catalogs.ModelDefinition {
	if s == nil || s.catalog == nil {
		return nil
	}
	definitions := make([]catalogs.ModelDefinition, 0, len(s.routableDefinitions))
	for _, id := range s.routableDefinitions {
		definition, err := s.catalog.Definition(id)
		if err != nil {
			continue
		}
		definitions = append(definitions, definition)
	}
	return definitions
}

// Names reports whether accepted membership contains a model name.
// It includes offerings without a ready adapter and canonical definitions.
// A credential or adapter gap does not remove accepted membership.
func (s *RoutableSnapshot) Names(modelID string) bool {
	if s == nil || strings.TrimSpace(modelID) == "" {
		return false
	}
	var valid bool
	modelID, valid = s.ResolveAlias(modelID)
	if !valid {
		return false
	}

	_, present := s.catalogNames[modelID]
	return present
}

// ResolveRoute resolves a provider-scoped route ID or a canonical definition
// ID to the first stable routable offering.
func (s *RoutableSnapshot) ResolveRoute(modelID string) (Route, bool) {
	if s == nil || strings.TrimSpace(modelID) == "" {
		return Route{}, false
	}
	var valid bool
	modelID, valid = s.ResolveAlias(modelID)
	if !valid {
		return Route{}, false
	}

	if index, exists := s.routesByID[modelID]; exists {
		return cloneRoute(s.routes[index]), true
	}
	if indexes := s.routesByDefinition[catalogs.ModelDefinitionID(modelID)]; len(indexes) > 0 {
		return cloneRoute(s.routes[indexes[0]]), true
	}
	return Route{}, false
}

// ResolveOperation resolves only routes that support one exact operation.
func (s *RoutableSnapshot) ResolveOperation(
	modelID string,
	operation catalogs.ProviderOperation,
) (Route, bool) {
	if s == nil || strings.TrimSpace(modelID) == "" {
		return Route{}, false
	}
	var valid bool
	modelID, valid = s.ResolveAlias(modelID)
	if !valid {
		return Route{}, false
	}

	if index, exists := s.routesByID[modelID]; exists && s.routes[index].Supports(operation) {
		return cloneRoute(s.routes[index]), true
	}
	for _, index := range s.routesByDefinition[catalogs.ModelDefinitionID(modelID)] {
		if s.routes[index].Supports(operation) {
			return cloneRoute(s.routes[index]), true
		}
	}
	return Route{}, false
}

// Definition returns one caller-owned definition from this exact generation.
func (s *RoutableSnapshot) Definition(
	id catalogs.ModelDefinitionID,
) (catalogs.ModelDefinition, error) {
	if s == nil || s.catalog == nil {
		return catalogs.ModelDefinition{}, ErrCatalogRequired
	}
	return s.catalog.Definition(id)
}

// RouteTokenizer returns the provider model ID and the catalog tokenizer family for one route.
// The tokenizer is empty when the definition has no architecture fact.
func (s *RoutableSnapshot) RouteTokenizer(modelID string) (providerModelID, tokenizer string, ok bool) {
	route, ok := s.ResolveRoute(modelID)
	if !ok {
		return "", "", false
	}
	definition, err := s.Definition(route.DefinitionID)
	if err == nil && definition.Weights.Architecture != nil {
		tokenizer = definition.Weights.Architecture.Tokenizer.String()
	}
	return string(route.ProviderModelID), tokenizer, true
}

// Offering returns one caller-owned offering from this exact generation.
func (s *RoutableSnapshot) Offering(route Route) (catalogs.ProviderOffering, error) {
	if s == nil || s.catalog == nil {
		return catalogs.ProviderOffering{}, ErrCatalogRequired
	}
	return s.catalog.Offering(route.ProviderID, route.ProviderModelID)
}

// PagePriceFor returns what one model charges to read one page of a document,
// in USD, only when the offering declares page billing.
func (s *RoutableSnapshot) PagePriceFor(
	modelID string,
	operation catalogs.ProviderOperation,
) (float64, bool) {
	route, found := s.ResolveOperation(modelID, operation)
	if !found {
		return 0, false
	}
	return s.routePagePrice(route)
}

// LowestSearchUnitPrice returns the cheapest search unit price this generation
// publishes for one model's rerank offerings.
//
// It answers the question a spend budget has before a route exists: what is the
// least this rerank call can cost? The planner picks the offering afterwards,
// so no exact price is knowable yet, and the cheapest one is the only bound
// that refuses no work the account could have paid for. An offering that bills
// tokens rather than search units states no floor at all before the provider
// has read the documents, so it answers nothing and the budget refuses nothing.
func (s *RoutableSnapshot) LowestSearchUnitPrice(modelID string) (float64, bool) {
	if s == nil {
		return 0, false
	}
	lowest, found := 0.0, false
	for _, index := range s.matchingRouteIndexes(modelID) {
		route := s.routes[index]
		if !route.Supports(catalogs.ProviderOperationRerank) {
			continue
		}
		offering, err := s.Offering(route)
		if err != nil || offering.Pricing == nil || offering.Pricing.Operations == nil {
			continue
		}
		if offering.Pricing.Operations.RerankBasis != catalogs.ModelRerankBasisSearchUnit {
			continue
		}
		unit := offering.Pricing.Operations.SearchUnit
		if unit == nil || *unit < 0 {
			continue
		}
		if !found || *unit < lowest {
			lowest, found = *unit, true
		}
	}
	return lowest, found
}

// LowestPagePrice returns the cheapest page price this generation publishes for
// one operation.
//
// It answers the question a caller has before a route exists: what is the least
// this document can cost to read? The planner picks the offering afterwards, so
// no exact price is knowable yet, and the cheapest one is the only bound that
// refuses no work the account could have paid for.
func (s *RoutableSnapshot) LowestPagePrice(operation catalogs.ProviderOperation) (float64, bool) {
	if s == nil {
		return 0, false
	}
	lowest, found := 0.0, false
	for _, route := range s.routes {
		if !route.Supports(operation) {
			continue
		}
		price, priced := s.routePagePrice(route)
		if !priced {
			continue
		}
		if !found || price < lowest {
			lowest, found = price, true
		}
	}
	return lowest, found
}

// routePagePrice reads the per-page price one route's offering publishes. The
// token-billed offering returns no page price.
func (s *RoutableSnapshot) routePagePrice(route Route) (float64, bool) {
	offering, err := s.Offering(route)
	if err != nil {
		return 0, false
	}
	if offering.Billing == nil || offering.Billing.Recognition == nil ||
		offering.Billing.Recognition.Basis != catalogs.RecognitionBillingPages ||
		offering.Pricing == nil || offering.Pricing.Operations == nil ||
		offering.Pricing.Currency != catalogs.ModelPricingCurrencyUSD {
		return 0, false
	}
	page := offering.Pricing.Operations.PageInput
	if page == nil || *page < 0 {
		return 0, false
	}
	return *page, true
}

func cloneRoutes(source []Route) []Route {
	result := make([]Route, len(source))
	for index, route := range source {
		result[index] = cloneRoute(route)
	}
	return result
}

func cloneRoute(route Route) Route {
	copyRoute := route
	copyRoute.Operations = append([]catalogs.ProviderOperation(nil), route.Operations...)
	copyRoute.Endpoints = append([]catalogs.ProviderOfferingEndpoint(nil), route.Endpoints...)
	if route.PromptCache != nil {
		value := *route.PromptCache
		copyRoute.PromptCache = &value
	}
	return copyRoute
}

// DiscoveryCacheIdentity names this immutable runtime view across process lifetimes.
// Adapter changes create a new view even when the catalog generation is unchanged.
func (s *RoutableSnapshot) DiscoveryCacheIdentity() string {
	if s == nil {
		return ""
	}
	return s.discoveryCacheIdentity
}
