package view

import (
	"math/big"
	"sort"
	"strconv"
	"strings"

	starmapcatalogs "github.com/agentstation/starmap/pkg/catalogs"

	runtimecatalog "github.com/agentstation/starport/internal/catalog"
	"github.com/agentstation/starport/internal/catalog/disclosure"
)

// Models projects every routable model definition in the snapshot. A nil
// snapshot projects to nil.
func Models(snapshot *runtimecatalog.RoutableSnapshot) []ModelInfo {
	return models(snapshot, nil)
}

// ModelsForViewer projects permitted routable models.
func ModelsForViewer(snapshot *runtimecatalog.RoutableSnapshot, policy disclosure.Policy) []ModelInfo {
	return models(snapshot, policy)
}

func models(snapshot *runtimecatalog.RoutableSnapshot, policy runtimecatalog.DisclosurePolicy) []ModelInfo {
	if snapshot == nil {
		return nil
	}
	definitions := snapshot.Definitions()
	models := make([]ModelInfo, 0, len(definitions))
	for _, definition := range definitions {
		routes := permittedRoutes(snapshot.RoutesForDefinition(definition.ID), policy)
		if len(routes) == 0 {
			continue
		}
		created := definition.CreatedAt.Unix()
		if !definition.Metadata.ReleaseDate.IsZero() {
			created = definition.Metadata.ReleaseDate.Unix()
		}
		ownedBy := ""
		if len(definition.AuthorIDs) > 0 {
			ownedBy = string(definition.AuthorIDs[0])
		}
		model := ModelInfo{
			ID:      string(definition.ID),
			Object:  "model",
			Created: created,
			OwnedBy: ownedBy,
		}
		enrichModelInfo(snapshot, definition, routes, &model)
		if policy != nil && model.Lineage != nil {
			if !policy.AllowsDefinition(starmapcatalogs.ModelDefinitionID(model.Lineage.Parent)) {
				model.Lineage.Parent = ""
			}
			if !policy.AllowsDefinition(starmapcatalogs.ModelDefinitionID(model.Lineage.Root)) {
				model.Lineage.Root = ""
			}
		}
		models = append(models, model)
	}
	return models
}

func enrichModelInfo(
	snapshot *runtimecatalog.RoutableSnapshot,
	definition starmapcatalogs.ModelDefinition,
	routes []runtimecatalog.Route,
	model *ModelInfo,
) {
	if snapshot == nil || model == nil {
		return
	}
	model.CanonicalSlug = string(definition.ID)
	model.Name = definition.Name
	model.Description = definition.Description
	if definition.Weights.Architecture != nil {
		model.Architecture = &ModelArchitecture{
			InputModalities:  modelInputModalities(definition),
			OutputModalities: modelOutputModalities(definition),
			Tokenizer:        definition.Weights.Architecture.Tokenizer.String(),
		}
	} else {
		model.Architecture = &ModelArchitecture{
			InputModalities:  modelInputModalities(definition),
			OutputModalities: modelOutputModalities(definition),
		}
	}
	model.SupportedParameters = supportedModelParameters(definition)
	model.Authors = modelAuthors(snapshot, definition)
	if len(definition.Metadata.Tags) > 0 {
		tags := make([]string, 0, len(definition.Metadata.Tags))
		for _, tag := range definition.Metadata.Tags {
			tags = append(tags, string(tag))
		}
		model.Tags = tags
	}
	model.Lineage = modelLineage(definition)
	if cutoff := definition.Metadata.KnowledgeCutoff; cutoff != nil && !cutoff.IsZero() {
		model.KnowledgeCutoff = cutoff.Format("2006-01-02")
	}
	if definition.Weights.Open != nil {
		open := *definition.Weights.Open
		model.OpenWeights = &open
	}
	if len(routes) == 0 {
		return
	}
	model.Offerings = modelOfferings(snapshot, routes)
	offering, err := snapshot.Offering(routes[0])
	if err != nil {
		return
	}
	if offering.Limits != nil {
		contextLength := boundedModelInt(offering.Limits.ContextWindow)
		model.Context = &contextLength
		model.TopProvider = &TopProviderInfo{
			ContextLength:       contextLength,
			MaxCompletionTokens: boundedModelInt(offering.Limits.OutputTokens),
		}
	}
	if offering.Pricing != nil && offering.Pricing.Tokens != nil {
		model.Pricing = &ModelPricing{Currency: offering.Pricing.Currency.String()}
		if offering.Pricing.Tokens.Input != nil {
			model.Pricing.Prompt = formatTokenPrice(offering.Pricing.Tokens.Input)
		}
		if offering.Pricing.Tokens.Output != nil {
			model.Pricing.Completion = formatTokenPrice(offering.Pricing.Tokens.Output)
		}
	}
}

func modelAuthors(
	snapshot *runtimecatalog.RoutableSnapshot,
	definition starmapcatalogs.ModelDefinition,
) []ModelAuthorInfo {
	if len(definition.AuthorIDs) == 0 {
		return nil
	}
	authors := make([]ModelAuthorInfo, 0, len(definition.AuthorIDs))
	for _, authorID := range definition.AuthorIDs {
		info := ModelAuthorInfo{ID: string(authorID)}
		if author, err := snapshot.Catalog().Author(authorID); err == nil {
			info.Name = author.Name
		}
		authors = append(authors, info)
	}
	return authors
}

func modelLineage(definition starmapcatalogs.ModelDefinition) *ModelLineageInfo {
	lineage := definition.Lineage
	if lineage.Family == "" && lineage.Root == nil && lineage.Parent == nil {
		return nil
	}
	info := &ModelLineageInfo{Family: lineage.Family}
	if lineage.Root != nil {
		info.Root = string(*lineage.Root)
	}
	if lineage.Parent != nil {
		info.Parent = string(*lineage.Parent)
	}
	return info
}

func modelOfferings(
	snapshot *runtimecatalog.RoutableSnapshot,
	routes []runtimecatalog.Route,
) []ModelOfferingInfo {
	offerings := make([]ModelOfferingInfo, 0, len(routes))
	for _, route := range routes {
		offering, err := snapshot.Offering(route)
		if err != nil {
			continue
		}
		info := ModelOfferingInfo{
			Provider:        string(offering.ProviderID),
			ProviderModelID: string(offering.ProviderModelID),
			Availability:    string(offering.Availability),
			Lifecycle:       string(offering.Lifecycle),
		}
		if provider, err := snapshot.Catalog().Provider(offering.ProviderID); err == nil {
			info.ProviderName = provider.Name
		}
		if offering.Limits != nil {
			contextLength := boundedModelInt(offering.Limits.ContextWindow)
			maxCompletion := boundedModelInt(offering.Limits.OutputTokens)
			info.ContextLength = &contextLength
			info.MaxCompletionTokens = &maxCompletion
			// Zero means the catalog states no bound, which is a different
			// answer than a bound of none and stays unreported.
			if offering.Limits.MaxDocuments > 0 {
				maxDocuments := boundedModelInt(offering.Limits.MaxDocuments)
				info.MaxDocuments = &maxDocuments
			}
		}
		info.Pricing = offeringPricing(offering.Pricing)
		info.Billing = offeringBilling(offering.Billing)
		info.Operations = offeringOperations(route)
		offerings = append(offerings, info)
	}
	sort.Slice(offerings, func(left, right int) bool {
		if offerings[left].Provider != offerings[right].Provider {
			return offerings[left].Provider < offerings[right].Provider
		}
		return offerings[left].ProviderModelID < offerings[right].ProviderModelID
	})
	return offerings
}

// offeringOperations names what one offering serves. The catalog already
// filtered the list to the operations the compiled adapter implements, so this
// is what a caller can actually reach rather than what the provider advertises.
func offeringOperations(route runtimecatalog.Route) []string {
	if len(route.Operations) == 0 {
		return nil
	}
	operations := make([]string, 0, len(route.Operations))
	for _, operation := range route.Operations {
		operations = append(operations, string(operation))
	}
	sort.Strings(operations)
	return operations
}

// offeringPricing projects the prices one offering publishes.
//
// An offering that reads documents may publish a page price and no token price
// at all, so the token block alone no longer decides whether there is anything
// to report. A reader that saw no pricing on such an offering would take a
// priced page for a free one.
func offeringPricing(pricing *starmapcatalogs.ModelPricing) *OfferingPricingInfo {
	if pricing == nil {
		return nil
	}
	page := formatPagePrice(pricing)
	searchUnit := formatSearchUnitPrice(pricing)
	if pricing.Tokens == nil && page == "" && searchUnit == "" {
		return nil
	}
	info := &OfferingPricingInfo{
		PageInput:  page,
		SearchUnit: searchUnit,
		Currency:   pricing.Currency.String(),
	}
	if pricing.Tokens != nil {
		info.Prompt = formatTokenPrice(pricing.Tokens.Input)
		info.Completion = formatTokenPrice(pricing.Tokens.Output)
		info.Reasoning = formatTokenPrice(pricing.Tokens.Reasoning)
		info.CacheRead = formatTokenPrice(pricing.Tokens.CacheRead)
		info.CacheWrite = formatTokenPrice(pricing.Tokens.CacheWrite)
		info.AudioInput = formatTokenPrice(pricing.Tokens.AudioInput)
		info.AudioOutput = formatTokenPrice(pricing.Tokens.AudioOutput)
	}
	return info
}

// formatPagePrice reads the per-page cost of one document page. It is already
// a whole-page number, so unlike a token price it needs no scaling.
func formatPagePrice(pricing *starmapcatalogs.ModelPricing) string {
	if pricing.Operations == nil || pricing.Operations.PageInput == nil {
		return ""
	}
	return plainDecimal(*pricing.Operations.PageInput)
}

// formatSearchUnitPrice reads what one rerank search unit costs. Like a page
// price it is already a whole-unit number, and unlike one it reports only on an
// offering that says it bills search units: an offering that bills the tokens
// it reads may carry a stale figure here, and reporting it would price a turn
// in a unit the provider never charges.
func formatSearchUnitPrice(pricing *starmapcatalogs.ModelPricing) string {
	if pricing.Operations == nil || pricing.Operations.SearchUnit == nil {
		return ""
	}
	if pricing.Operations.RerankBasis != starmapcatalogs.ModelRerankBasisSearchUnit {
		return ""
	}
	return plainDecimal(*pricing.Operations.SearchUnit)
}

func formatTokenPrice(cost *starmapcatalogs.ModelTokenCost) string {
	if cost == nil {
		return ""
	}
	if cost.PerToken == 0 && cost.Per1M != 0 {
		return perMillionToPerToken(cost.Per1M)
	}
	return plainDecimal(cost.PerToken)
}

// plainDecimal writes the shortest decimal that reads back as value, with no
// exponent, so a reader sees 0.00000017 and not 1.7e-07.
func plainDecimal(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64)
}

// perMillionToPerToken divides the decimal the catalog published, not its
// binary value. In float64, 0.17 / 1e6 is 1.7000000000000001e-07; in decimal
// it is 0.00000017, which is the price the provider states.
func perMillionToPerToken(perMillion float64) string {
	published := plainDecimal(perMillion)
	price, ok := new(big.Rat).SetString(published)
	if !ok {
		return published
	}
	price.Quo(price, big.NewRat(1_000_000, 1))
	_, fraction, _ := strings.Cut(published, ".")
	text := price.FloatString(len(fraction) + 6)
	text = strings.TrimRight(text, "0")
	return strings.TrimSuffix(text, ".")
}

func boundedModelInt(value int64) int {
	maxInt := int64(^uint(0) >> 1)
	if value > maxInt {
		return int(maxInt)
	}
	return int(value)
}

func modelInputModalities(definition starmapcatalogs.ModelDefinition) []string {
	if definition.Capabilities.Features == nil {
		return nil
	}
	result := make([]string, 0, len(definition.Capabilities.Features.Modalities.Input))
	for _, modality := range definition.Capabilities.Features.Modalities.Input {
		result = append(result, modality.String())
	}
	return result
}

func modelOutputModalities(definition starmapcatalogs.ModelDefinition) []string {
	if definition.Capabilities.Features == nil {
		return nil
	}
	result := make([]string, 0, len(definition.Capabilities.Features.Modalities.Output))
	for _, modality := range definition.Capabilities.Features.Modalities.Output {
		result = append(result, modality.String())
	}
	return result
}

func supportedModelParameters(definition starmapcatalogs.ModelDefinition) []string {
	features := definition.Capabilities.Features
	if features == nil {
		return nil
	}
	parameters := make([]string, 0, 17)
	for _, item := range []struct {
		name      string
		supported bool
	}{
		{"tools", features.Tools},
		{"tool_choice", features.ToolChoice},
		{"web_search_options", features.WebSearch},
		{"reasoning", features.Reasoning},
		{"reasoning_effort", features.ReasoningEffort},
		{"temperature", features.Temperature},
		{"top_p", features.TopP},
		{"top_k", features.TopK},
		{"max_tokens", features.MaxTokens || features.MaxOutputTokens},
		{"stop", features.Stop},
		{"frequency_penalty", features.FrequencyPenalty},
		{"presence_penalty", features.PresencePenalty},
		{"logit_bias", features.LogitBias},
		{"seed", features.Seed},
		{"logprobs", features.Logprobs},
		{"top_logprobs", features.TopLogprobs},
		{"n", features.N},
		{"response_format", features.StructuredOutputs},
	} {
		if item.supported {
			parameters = append(parameters, item.name)
		}
	}
	return parameters
}
