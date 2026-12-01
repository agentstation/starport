package connectors

import (
	"context"
)

// Connector defines the interface for LLM provider integrations
type Connector interface {
	// Chat performs a chat completion request
	Chat(ctx context.Context, req *ChatRequest) (*ChatResponse, error)

	// ChatStream performs a streaming chat completion request
	ChatStream(ctx context.Context, req *ChatRequest) (ChatStream, error)

	// Embeddings generates embeddings for the given input
	Embeddings(ctx context.Context, req *EmbeddingsRequest) (*EmbeddingsResponse, error)

	// Name returns the provider name
	Name() string

	// Close cleans up any resources
	Close() error
}

// ChatStream represents a streaming response from the provider
type ChatStream interface {
	// Recv receives the next chunk of the response
	// Returns io.EOF when the stream is complete
	Recv() (*ChatStreamChunk, error)

	// Close closes the stream
	Close() error
}

// StreamCompletion reports an observed protocol completion marker after Recv.
// A transport EOF alone does not establish complete provider usage.
type StreamCompletion interface {
	CompletionObserved() bool
}
