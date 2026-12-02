package connectors

import "github.com/agentstation/starmap/pkg/catalogs"

// Only tests use these constructors. Production uses TransportRegistry.NewProviderConnector.

// NewConnector composes catalog-selected endpoint protocols for one provider.
func NewConnector(
	provider string,
	endpointTypes []catalogs.EndpointType,
	config ProviderConfig,
) (Connector, error) {
	registry, err := ProductionTransportRegistry()
	if err != nil {
		return nil, err
	}
	return registry.NewProviderConnector(catalogs.ProviderID(provider), endpointTypes, config)
}

// NewAnthropicConnector creates a new Anthropic connector
func NewAnthropicConnector(config ProviderConfig) (*AnthropicConnector, error) {
	return newAnthropicConnector(string(catalogs.ProviderIDAnthropic), config)
}

// NewGoogleAIStudioConnector creates a new Google AI Studio connector
func NewGoogleAIStudioConnector(config ProviderConfig) (*GoogleAIStudioConnector, error) {
	return newGoogleAIStudioConnector(string(catalogs.ProviderIDGoogleAIStudio), config)
}

// NewOllamaConnector creates a new Ollama connector
func NewOllamaConnector(config ProviderConfig) (*OllamaConnector, error) {
	return newOllamaConnector(string(catalogs.ProviderIDOllama), config)
}

// NewVertexAIConnector creates a new Vertex AI connector
func NewVertexAIConnector(config ProviderConfig) (*VertexAIConnector, error) {
	return newGoogleCloudConnector(string(catalogs.ProviderIDGoogleVertex), config)
}
