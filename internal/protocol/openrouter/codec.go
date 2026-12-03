// Package openrouter adapts the OpenRouter HTTP protocol to canonical inference values.
package openrouter

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/agentstation/starport/internal/inference"
)

const (
	functionToolType = "function"
	// contentTypeImageURL is the part type a generated image carries. It is
	// the same word an image input uses, so a caller sends back what it
	// received without translating.
	contentTypeImageURL = "image_url"
	// contentTypeText is the part type plain text carries. A response format
	// and a rerank document both name it, so the three sites share one spelling.
	contentTypeText = "text"
)

// ChatRequest is the OpenRouter chat-completions wire request.
type ChatRequest struct {
	Model               string               `json:"model,omitempty"`
	Models              []string             `json:"models,omitempty"`
	Messages            []Message            `json:"messages"`
	Temperature         *float32             `json:"temperature,omitempty"`
	TopP                *float32             `json:"top_p,omitempty"`
	TopK                *int                 `json:"top_k,omitempty"`
	N                   *int                 `json:"n,omitempty"`
	Stream              bool                 `json:"stream,omitempty"`
	StreamOptions       *StreamOptions       `json:"stream_options,omitempty"`
	Stop                json.RawMessage      `json:"stop,omitempty"`
	MaxTokens           *int                 `json:"max_tokens,omitempty"`
	MaxCompletionTokens *int                 `json:"max_completion_tokens,omitempty"`
	PresencePenalty     *float32             `json:"presence_penalty,omitempty"`
	FrequencyPenalty    *float32             `json:"frequency_penalty,omitempty"`
	RepetitionPenalty   *float32             `json:"repetition_penalty,omitempty"`
	MinP                *float32             `json:"min_p,omitempty"`
	TopA                *float32             `json:"top_a,omitempty"`
	LogitBias           map[string]int       `json:"logit_bias,omitempty"`
	LogProbs            *bool                `json:"logprobs,omitempty"`
	TopLogProbs         *int                 `json:"top_logprobs,omitempty"`
	User                string               `json:"user,omitempty"`
	Seed                *int                 `json:"seed,omitempty"`
	Tools               []Tool               `json:"tools,omitempty"`
	ToolChoice          json.RawMessage      `json:"tool_choice,omitempty"`
	ParallelToolCalls   *bool                `json:"parallel_tool_calls,omitempty"`
	ResponseFormat      *ResponseFormat      `json:"response_format,omitempty"`
	Reasoning           *Reasoning           `json:"reasoning,omitempty"`
	ReasoningEffort     string               `json:"reasoning_effort,omitempty"`
	Provider            *ProviderPreferences `json:"provider,omitempty"`
	Preset              string               `json:"preset,omitempty"`
	Route               string               `json:"route,omitempty"`
	Transforms          []string             `json:"transforms,omitempty"`
	Plugins             []json.RawMessage    `json:"plugins,omitempty"`
	Usage               json.RawMessage      `json:"usage,omitempty"`
	Debug               json.RawMessage      `json:"debug,omitempty"`

	// Modalities names what the caller will accept back. Absent means text,
	// which is what every model served before this field existed.
	Modalities []string `json:"modalities,omitempty"`
	// Audio configures the spoken answer that Modalities asks for.
	Audio *AudioConfig `json:"audio,omitempty"`
}

// AudioConfig selects the voice and container for a spoken answer. A provider
// that serves audio requires both, and neither carries a gateway default.
type AudioConfig struct {
	Voice  string `json:"voice,omitempty"`
	Format string `json:"format,omitempty"`
}

// DecodedChat contains canonical inference and OpenRouter routing policy.
type DecodedChat struct {
	Inference inference.ChatRequest
	Route     string
	Provider  *ProviderPreferences
	// Preset names a stored preset the request selects by body field.
	Preset string
	// UnenforcedProviderFields names documented OpenRouter fields this request
	// used that Starport accepts but cannot yet enforce, in sorted order. It
	// covers both provider-routing preferences and top-level gateway fields,
	// because the caller reads one list and only cares which promises were not
	// kept.
	UnenforcedProviderFields []string
}

// ProviderPreferences is the OpenRouter provider-routing policy.
type ProviderPreferences struct {
	Order             []string        `json:"order,omitempty"`
	Only              []string        `json:"only,omitempty"`
	Ignore            []string        `json:"ignore,omitempty"`
	AllowFallbacks    *bool           `json:"allow_fallbacks,omitempty"`
	RequireParameters *bool           `json:"require_parameters,omitempty"`
	DataCollection    string          `json:"data_collection,omitempty"`
	ZDR               *bool           `json:"zdr,omitempty"`
	Quantizations     []string        `json:"quantizations,omitempty"`
	Experimental      json.RawMessage `json:"experimental,omitempty"`
	Sort              string          `json:"sort,omitempty"`
	MaxPrice          *MaxPrice       `json:"max_price,omitempty"`
}

// Message is one OpenRouter chat message.
type Message struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content,omitempty"`
	Reasoning  string          `json:"reasoning,omitempty"`
	Name       string          `json:"name,omitempty"`
	ToolCalls  []ToolCall      `json:"tool_calls,omitempty"`
	ToolCallID string          `json:"tool_call_id,omitempty"`
}

// ContentPart is one OpenRouter multipart message input.
type ContentPart struct {
	Type         string        `json:"type"`
	Text         string        `json:"text,omitempty"`
	ImageURL     *ImageURL     `json:"image_url,omitempty"`
	InputAudio   *InputAudio   `json:"input_audio,omitempty"`
	File         *File         `json:"file,omitempty"`
	VideoURL     *VideoURL     `json:"video_url,omitempty"`
	CacheControl *CacheControl `json:"cache_control,omitempty"`
}

// ImageURL is one OpenRouter image input.
type ImageURL struct {
	URL    string `json:"url"`
	Detail string `json:"detail,omitempty"`
}

// InputAudio is an audio input. Data is raw base64 with no data URL prefix,
// which is why Format names the container beside it.
type InputAudio struct {
	Data   string `json:"data"`
	Format string `json:"format,omitempty"`
}

// File is a document input. FileData holds a data URL, and FileID names a
// document this gateway stores for the requesting account.
type File struct {
	Filename string `json:"filename,omitempty"`
	FileData string `json:"file_data,omitempty"`
	FileID   string `json:"file_id,omitempty"`
}

// VideoURL is a video input.
type VideoURL struct {
	URL string `json:"url"`
}

// CacheControl marks an ephemeral prompt-cache breakpoint.
type CacheControl struct {
	Type string `json:"type"`
}

// Tool is an OpenRouter function tool.
type Tool struct {
	Type     string   `json:"type"`
	Function Function `json:"function"`
}

// Function defines an OpenRouter function tool.
type Function struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters"`
}

// ToolCall is an OpenRouter function call.
type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function FunctionCall `json:"function"`
}

// FunctionCall is one requested function invocation.
type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// StreamOptions controls OpenRouter stream usage events.
type StreamOptions struct {
	IncludeUsage bool `json:"include_usage,omitempty"`
}

// ResponseFormat is the OpenRouter response-format contract.
type ResponseFormat struct {
	Type       string      `json:"type"`
	JSONSchema *JSONSchema `json:"json_schema,omitempty"`
}

// JSONSchema describes one structured output.
type JSONSchema struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Schema      json.RawMessage `json:"schema"`
	Strict      bool            `json:"strict,omitempty"`
}

// Reasoning configures OpenRouter reasoning behavior.
type Reasoning struct {
	Effort    string `json:"effort,omitempty"`
	MaxTokens *int   `json:"max_tokens,omitempty"`
	Exclude   bool   `json:"exclude,omitempty"`
}

// DecodeChat decodes one strict OpenRouter request into canonical inference.
func DecodeChat(reader io.Reader) (DecodedChat, error) {
	var wire ChatRequest
	if err := decodeStrict(reader, &wire); err != nil {
		return DecodedChat{}, err
	}
	if wire.MaxTokens != nil && wire.MaxCompletionTokens != nil {
		return DecodedChat{}, fmt.Errorf("max_tokens and max_completion_tokens cannot both be set")
	}
	if err := validateProviderPreferences(wire.Provider); err != nil {
		return DecodedChat{}, err
	}
	messages := make([]inference.Message, len(wire.Messages))
	for index, message := range wire.Messages {
		converted, err := decodeMessage(message)
		if err != nil {
			return DecodedChat{}, fmt.Errorf("messages[%d]: %w", index, err)
		}
		messages[index] = converted
	}
	tools, err := decodeTools(wire.Tools)
	if err != nil {
		return DecodedChat{}, err
	}
	toolChoice, err := decodeToolChoice(wire.ToolChoice)
	if err != nil {
		return DecodedChat{}, err
	}
	stop, err := decodeStop(wire.Stop)
	if err != nil {
		return DecodedChat{}, err
	}
	output, err := decodeResponseFormat(wire.ResponseFormat)
	if err != nil {
		return DecodedChat{}, err
	}
	parser, err := decodePlugins(wire.Plugins)
	if err != nil {
		return DecodedChat{}, err
	}
	maxTokens := wire.MaxCompletionTokens
	if maxTokens == nil {
		maxTokens = wire.MaxTokens
	}
	reasoning := inference.Reasoning{Effort: inference.ReasoningEffort(wire.ReasoningEffort)}
	if wire.Reasoning != nil {
		if wire.Reasoning.Effort != "" {
			reasoning.Effort = inference.ReasoningEffort(wire.Reasoning.Effort)
		}
		reasoning.MaxTokens = wire.Reasoning.MaxTokens
		reasoning.Exclude = wire.Reasoning.Exclude
	}
	extensions := make(map[string]json.RawMessage)
	putExtension(extensions, "top_k", wire.TopK)
	putExtension(extensions, "repetition_penalty", wire.RepetitionPenalty)
	putExtension(extensions, "min_p", wire.MinP)
	putExtension(extensions, "top_a", wire.TopA)
	putExtension(extensions, "logprobs", wire.LogProbs)
	putExtension(extensions, "top_logprobs", wire.TopLogProbs)
	// transforms names OpenRouter gateway work, not a provider request
	// field. Forwarding it upstream makes a provider reject a request it
	// would otherwise serve, so it is reported instead. plugins is decoded
	// above into a canonical option this gateway enforces itself.
	if len(extensions) == 0 {
		extensions = nil
	}
	return DecodedChat{
		Inference: inference.ChatRequest{
			Model: wire.Model, FallbackModels: append([]string(nil), wire.Models...), Messages: messages,
			Sampling: inference.Sampling{
				Temperature: wire.Temperature, TopP: wire.TopP, CandidateCount: wire.N,
				MaxTokens: maxTokens, Stop: stop, PresencePenalty: wire.PresencePenalty,
				FrequencyPenalty: wire.FrequencyPenalty, LogitBias: wire.LogitBias, Seed: wire.Seed,
			},
			Tools: tools, ToolChoice: toolChoice, ParallelToolCalls: wire.ParallelToolCalls,
			Output: output, Reasoning: reasoning,
			OutputModalities: decodeModalities(wire.Modalities),
			AudioOutput:      decodeAudioConfig(wire.Audio),
			DocumentParser:   parser,
			Stream:           wire.Stream, User: wire.User, Extensions: extensions,
			StreamOptions: inference.StreamOptions{IncludeUsage: wire.StreamOptions != nil && wire.StreamOptions.IncludeUsage},
		},
		Route: wire.Route, Provider: wire.Provider, Preset: wire.Preset,
		UnenforcedProviderFields: unenforcedFields(&wire),
	}, nil
}

// EmbeddingRequest is the OpenRouter embeddings wire request.
type EmbeddingRequest struct {
	Model          string          `json:"model"`
	Input          json.RawMessage `json:"input"`
	EncodingFormat string          `json:"encoding_format,omitempty"`
	Dimensions     *int            `json:"dimensions,omitempty"`
	User           string          `json:"user,omitempty"`
}

// DecodeEmbedding decodes one strict OpenRouter embeddings request.
func DecodeEmbedding(reader io.Reader) (inference.EmbeddingRequest, error) {
	var wire EmbeddingRequest
	if err := decodeStrict(reader, &wire); err != nil {
		return inference.EmbeddingRequest{}, err
	}
	input, err := decodeEmbeddingInput(wire.Input)
	if err != nil {
		return inference.EmbeddingRequest{}, err
	}
	return inference.EmbeddingRequest{
		Model: wire.Model, Input: input, EncodingFormat: wire.EncodingFormat,
		Dimensions: wire.Dimensions, User: wire.User,
	}, nil
}

// ChatResponse is the OpenRouter chat-completions wire response.
type ChatResponse struct {
	ID                string   `json:"id"`
	Object            string   `json:"object"`
	Created           int64    `json:"created"`
	Model             string   `json:"model"`
	Provider          string   `json:"provider,omitempty"`
	Choices           []Choice `json:"choices"`
	Usage             Usage    `json:"usage"`
	SystemFingerprint *string  `json:"system_fingerprint"`
}

// Choice is one OpenRouter chat-completions result.
type Choice struct {
	Index              int             `json:"index"`
	Message            ResponseMessage `json:"message"`
	FinishReason       string          `json:"finish_reason"`
	NativeFinishReason string          `json:"native_finish_reason,omitempty"`
	LogProbs           *LogProbs       `json:"logprobs,omitempty"`
}

// ResponseMessage is one OpenRouter assistant message.
type ResponseMessage struct {
	Role      string     `json:"role"`
	Content   string     `json:"content"`
	Reasoning string     `json:"reasoning,omitempty"`
	ToolCalls []ToolCall `json:"tool_calls,omitempty"`
	// Images carries generated pictures, in the shape OpenRouter documents.
	Images []GeneratedImage `json:"images,omitempty"`
	// Audio carries a spoken answer. Content keeps the transcript beside it
	// rather than going empty, because a caller that cannot play audio still
	// has the answer.
	Audio *GeneratedAudio `json:"audio,omitempty"`
}

// GeneratedImage is one picture a model produced. It repeats the input part
// shape, so a caller sends back what it received without translating.
type GeneratedImage struct {
	Type     string    `json:"type"`
	ImageURL *ImageURL `json:"image_url,omitempty"`
	Index    int       `json:"index,omitempty"`
}

// GeneratedAudio is a spoken answer. Data is raw base64 with no data URL
// prefix, matching the audio input shape on the same wire.
type GeneratedAudio struct {
	Data       string `json:"data,omitempty"`
	Transcript string `json:"transcript,omitempty"`
	Format     string `json:"format,omitempty"`
}

// Usage is OpenRouter token accounting.
type Usage struct {
	PromptTokens           int                     `json:"prompt_tokens"`
	CompletionTokens       int                     `json:"completion_tokens"`
	TotalTokens            int                     `json:"total_tokens"`
	CompletionTokenDetails *CompletionTokenDetails `json:"completion_tokens_details,omitempty"`
	PromptTokenDetails     *PromptTokenDetails     `json:"prompt_tokens_details,omitempty"`
}

// PromptTokenDetails breaks the prompt total down. A caller that asked for a
// spoken turn reconciles its bill from the audio share, because a provider
// charges audio at a rate the plain input rate does not describe.
type PromptTokenDetails struct {
	AudioTokens int `json:"audio_tokens,omitempty"`
}

// CompletionTokenDetails contains reasoning-token accounting.
type CompletionTokenDetails struct {
	ReasoningTokens int `json:"reasoning_tokens"`
	// AudioTokens counts the audio share of CompletionTokens.
	AudioTokens int `json:"audio_tokens,omitempty"`
}

// LogProbs contains output-token log probabilities.
type LogProbs struct {
	Content []LogProb `json:"content"`
}

// LogProb is one output-token probability.
type LogProb struct {
	Token       string       `json:"token"`
	LogProb     float64      `json:"logprob"`
	Bytes       []int        `json:"bytes,omitempty"`
	TopLogProbs []TopLogProb `json:"top_logprobs"`
}

// TopLogProb is one alternate output token.
type TopLogProb struct {
	Token   string  `json:"token"`
	LogProb float64 `json:"logprob"`
	Bytes   []int   `json:"bytes,omitempty"`
}

// EncodeChat converts one canonical chat result to OpenRouter wire values.
func EncodeChat(response inference.ChatResponse) ChatResponse {
	choices := make([]Choice, len(response.Choices))
	for index, choice := range response.Choices {
		choices[index] = Choice{
			Index: choice.Index,
			Message: ResponseMessage{
				Role: string(choice.Message.Role), Content: messageText(choice.Message),
				Reasoning: choice.Message.Reasoning, ToolCalls: encodeToolCalls(choice.Message.ToolCalls),
				Images: encodeGeneratedImages(choice.Message.Content),
				Audio:  encodeGeneratedAudio(choice.Message.Content, messageText(choice.Message)),
			},
			FinishReason: choice.FinishReason, LogProbs: encodeLogProbs(choice.LogProbs),
		}
	}
	model := responseModel(response.Model, response.ModelUsed)
	return ChatResponse{
		ID: response.ID, Object: "chat.completion", Created: response.CreatedUnix,
		Model: model, Provider: providerFromModel(response.ModelUsed), Choices: choices,
		Usage: encodeUsage(response.Usage), SystemFingerprint: nullableString(response.SystemFingerprint),
	}
}

// EmbeddingResponse is the OpenRouter embeddings wire response.
type EmbeddingResponse struct {
	Object   string      `json:"object"`
	Data     []Embedding `json:"data"`
	Model    string      `json:"model"`
	Provider string      `json:"provider,omitempty"`
	Usage    *Usage      `json:"usage,omitempty"`
}

// Embedding is one OpenRouter embedding vector. Embedding holds a []float32,
// or a base64 string when the request named the base64 encoding format.
type Embedding struct {
	Object    string `json:"object"`
	Index     int    `json:"index"`
	Embedding any    `json:"embedding"`
}

// EncodeEmbedding converts one canonical embedding result to OpenRouter wire
// values. encodingFormat is the format the request named: base64 writes each
// vector as a base64 string, and any other value writes a float array.
func EncodeEmbedding(response inference.EmbeddingResponse, encodingFormat string) EmbeddingResponse {
	data := make([]Embedding, len(response.Data))
	for index, embedding := range response.Data {
		var vector any = embedding.Vector
		if encodingFormat == inference.EmbeddingEncodingBase64 {
			vector = embedding.Base64()
		}
		data[index] = Embedding{Object: "embedding", Index: embedding.Index, Embedding: vector}
	}
	var usage *Usage
	if !response.Usage.TokensUnknown && !response.Usage.Estimated {
		measured := encodeUsage(response.Usage)
		usage = &measured
	}
	return EmbeddingResponse{
		Object: "list", Data: data, Model: response.Model,
		Provider: providerFromModel(response.Model), Usage: usage,
	}
}

// StreamChunk is one OpenRouter SSE data value.
type StreamChunk struct {
	ID                string         `json:"id"`
	Object            string         `json:"object"`
	Created           int64          `json:"created"`
	Model             string         `json:"model"`
	Provider          string         `json:"provider,omitempty"`
	Choices           []StreamChoice `json:"choices"`
	Usage             *Usage         `json:"usage,omitempty"`
	SystemFingerprint *string        `json:"system_fingerprint,omitempty"`
}

// StreamChoice is one streamed OpenRouter choice.
type StreamChoice struct {
	Index        int          `json:"index"`
	Delta        MessageDelta `json:"delta"`
	FinishReason *string      `json:"finish_reason"`
	LogProbs     *LogProbs    `json:"logprobs,omitempty"`
}

// MessageDelta is one streamed OpenRouter message update.
type MessageDelta struct {
	Role      string     `json:"role,omitempty"`
	Content   string     `json:"content,omitempty"`
	Reasoning string     `json:"reasoning,omitempty"`
	ToolCalls []ToolCall `json:"tool_calls,omitempty"`
	// Images arrive whole in one delta, because a provider sends a finished
	// picture rather than a growing one.
	Images []GeneratedImage `json:"images,omitempty"`
	// Audio arrives in pieces. OpenRouter serves a spoken answer through
	// streaming alone, so this field is the only place it appears.
	Audio *GeneratedAudio `json:"audio,omitempty"`
}

// EncodeStream converts one canonical stream event to an OpenRouter chunk.
func EncodeStream(event inference.StreamEvent) StreamChunk {
	model := responseModel(event.Model, event.ModelUsed)
	chunk := StreamChunk{
		ID: event.ID, Object: "chat.completion.chunk", Created: event.CreatedUnix,
		Model: model, Provider: providerFromModel(event.ModelUsed), Choices: make([]StreamChoice, 0, len(event.Deltas)),
		SystemFingerprint: nullableString(event.SystemFingerprint),
	}
	if event.Usage != nil {
		usage := encodeUsage(*event.Usage)
		chunk.Usage = &usage
	}
	for _, delta := range event.Deltas {
		choice := StreamChoice{
			Index: delta.Index,
			Delta: MessageDelta{
				Role: string(delta.Role), Content: delta.Text, Reasoning: delta.Reasoning,
				ToolCalls: encodeToolCalls(delta.ToolCalls),
				Images:    encodeGeneratedImages(delta.Media), Audio: encodeAudioChunk(delta.Audio),
			},
			LogProbs: encodeLogProbs(delta.LogProbs),
		}
		if delta.FinishReason != "" {
			choice.FinishReason = &delta.FinishReason
		}
		chunk.Choices = append(chunk.Choices, choice)
	}
	return chunk
}

// StreamErrorChunk is the OpenRouter mid-stream error contract.
type StreamErrorChunk struct {
	ID      string         `json:"id,omitempty"`
	Object  string         `json:"object"`
	Created int64          `json:"created,omitempty"`
	Model   string         `json:"model,omitempty"`
	Error   ErrorDetail    `json:"error"`
	Choices []StreamChoice `json:"choices"`
}

// EncodeStreamError creates an OpenRouter mid-stream error chunk.
func EncodeStreamError(event inference.StreamEvent, code int, message string, metadata map[string]any) StreamErrorChunk {
	finishReason := "error"
	return StreamErrorChunk{
		ID: event.ID, Object: "chat.completion.chunk", Created: event.CreatedUnix,
		Model:   responseModel(event.Model, event.ModelUsed),
		Error:   ErrorDetail{Code: code, Message: message, Metadata: metadata},
		Choices: []StreamChoice{{Index: 0, Delta: MessageDelta{}, FinishReason: &finishReason}},
	}
}

// Model is one OpenRouter model resource.
type Model struct {
	ID                  string        `json:"id"`
	CanonicalSlug       string        `json:"canonical_slug,omitempty"`
	Name                string        `json:"name"`
	Created             int64         `json:"created"`
	Description         string        `json:"description,omitempty"`
	ContextLength       int           `json:"context_length"`
	Architecture        *Architecture `json:"architecture,omitempty"`
	Pricing             *Pricing      `json:"pricing,omitempty"`
	TopProvider         *TopProvider  `json:"top_provider,omitempty"`
	SupportedParameters []string      `json:"supported_parameters"`

	// Catalog facts beyond the OpenRouter baseline surface
	Authors         []ModelAuthor   `json:"authors,omitempty"`
	Tags            []string        `json:"tags,omitempty"`
	Lineage         *ModelLineage   `json:"lineage,omitempty"`
	KnowledgeCutoff string          `json:"knowledge_cutoff,omitempty"`
	OpenWeights     *bool           `json:"open_weights,omitempty"`
	Offerings       []ModelOffering `json:"offerings,omitempty"`
}

// ModelAuthor names one catalog author of a model.
type ModelAuthor struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// ModelLineage describes canonical model-family relationships.
type ModelLineage struct {
	Family string `json:"family,omitempty"`
	Root   string `json:"root,omitempty"`
	Parent string `json:"parent,omitempty"`
}

// ModelOffering is one provider's routable offering of a model.
type ModelOffering struct {
	Provider            string           `json:"provider"`
	ProviderName        string           `json:"provider_name,omitempty"`
	ProviderModelID     string           `json:"provider_model_id"`
	ContextLength       *int             `json:"context_length,omitempty"`
	MaxCompletionTokens *int             `json:"max_completion_tokens,omitempty"`
	Availability        string           `json:"availability,omitempty"`
	Lifecycle           string           `json:"lifecycle,omitempty"`
	Pricing             *OfferingPricing `json:"pricing,omitempty"`
	Billing             *OfferingBilling `json:"billing,omitempty"`
	// MaxDocuments is the longest document list this offering ranks in one
	// rerank request. A caller that sends more gets a refusal.
	MaxDocuments *int `json:"max_documents,omitempty"`
	// Operations names what this offering serves. A caller reads it to learn
	// which route answers for the model, because a model that reads documents
	// and a model that answers chat reach different paths.
	Operations []string `json:"operations,omitempty"`
}

// OfferingBilling declares the units used for recognition charges.
type OfferingBilling struct {
	Recognition *RecognitionBilling `json:"recognition,omitempty"`
}

// RecognitionBilling separates actual units from optional input estimates.
type RecognitionBilling struct {
	Basis             string                        `json:"basis"`
	InputPageEstimate *RecognitionInputPageEstimate `json:"input_page_estimate,omitempty"`
}

// RecognitionInputPageEstimate estimates input tokens per page, excluding output.
type RecognitionInputPageEstimate struct {
	Tokens      float64 `json:"tokens"`
	Source      string  `json:"source"`
	Assumptions string  `json:"assumptions"`
}

// OfferingPricing carries the published prices of one offering. The token
// dimensions price one token each. PageInput prices one document page.
type OfferingPricing struct {
	Prompt     string `json:"prompt,omitempty"`
	Completion string `json:"completion,omitempty"`
	Reasoning  string `json:"reasoning,omitempty"`
	CacheRead  string `json:"cache_read,omitempty"`
	CacheWrite string `json:"cache_write,omitempty"`
	// Audio tokens bill at their own rate wherever a provider meters them.
	AudioInput  string `json:"audio_input,omitempty"`
	AudioOutput string `json:"audio_output,omitempty"`
	// PageInput is the published charge for page-based billing.
	PageInput string `json:"page_input,omitempty"`
	// A search unit is the unit reranking bills in on the providers that
	// meter it: one query against a bounded document count. Such an offering
	// may publish no token price at all.
	SearchUnit string `json:"search_unit,omitempty"`
	Currency   string `json:"currency,omitempty"`
}

// Architecture describes one OpenRouter model architecture.
type Architecture struct {
	InputModalities  []string `json:"input_modalities"`
	OutputModalities []string `json:"output_modalities"`
	Tokenizer        string   `json:"tokenizer"`
	InstructType     *string  `json:"instruct_type"`
}

// Pricing contains OpenRouter per-token prices.
type Pricing struct {
	Prompt     string `json:"prompt"`
	Completion string `json:"completion"`
}

// TopProvider contains representative provider limits.
type TopProvider struct {
	ContextLength       int `json:"context_length"`
	MaxCompletionTokens int `json:"max_completion_tokens"`
}

// ModelList is the OpenRouter model-list response.
type ModelList struct {
	Data       []Model    `json:"data"`
	TotalCount int        `json:"total_count"`
	Links      ModelLinks `json:"links"`
}

// ModelLinks contains OpenRouter model-list pagination links.
type ModelLinks struct {
	Next *string `json:"next"`
}

// ErrorResponse is the OpenRouter error envelope.
type ErrorResponse struct {
	Error ErrorDetail `json:"error"`
}

// ErrorDetail is one OpenRouter API error.
type ErrorDetail struct {
	Code     int            `json:"code"`
	Message  string         `json:"message"`
	Metadata map[string]any `json:"metadata,omitempty"`
}

// WriteError writes one OpenRouter error response.
func WriteError(w http.ResponseWriter, status int, message string, metadata map[string]any) {
	_ = WriteJSON(w, status, ErrorResponse{Error: ErrorDetail{Code: status, Message: message, Metadata: metadata}})
}

// WriteJSON writes one OpenRouter JSON value.
func WriteJSON(w http.ResponseWriter, status int, value any) error {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	return json.NewEncoder(w).Encode(value)
}

func decodeStrict(reader io.Reader, target any) error {
	decoder := json.NewDecoder(reader)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		if err == nil {
			return fmt.Errorf("request body must contain one JSON value")
		}
		return err
	}
	return nil
}

func decodeMessage(wire Message) (inference.Message, error) {
	content, err := decodeContent(wire.Content)
	if err != nil {
		return inference.Message{}, err
	}
	toolCalls := make([]inference.ToolCall, len(wire.ToolCalls))
	for index, call := range wire.ToolCalls {
		if call.Type != "" && call.Type != functionToolType {
			return inference.Message{}, fmt.Errorf("tool_calls[%d].type must be function", index)
		}
		toolCalls[index] = inference.ToolCall{ID: call.ID, Name: call.Function.Name, Arguments: call.Function.Arguments}
	}
	return inference.Message{
		Role: inference.Role(wire.Role), Content: content, Reasoning: wire.Reasoning,
		Name: wire.Name, ToolCalls: toolCalls, ToolCallID: wire.ToolCallID,
	}, nil
}

func decodeContent(raw json.RawMessage) ([]inference.ContentPart, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	if trimmed[0] == '"' {
		var text string
		if err := json.Unmarshal(trimmed, &text); err != nil {
			return nil, err
		}
		return []inference.ContentPart{{Kind: inference.ContentText, Text: text}}, nil
	}
	var parts []ContentPart
	if err := json.Unmarshal(trimmed, &parts); err != nil {
		return nil, fmt.Errorf("content must be a string or content-part array: %w", err)
	}
	result := make([]inference.ContentPart, len(parts))
	for index, part := range parts {
		switch part.Type {
		case contentTypeText, "input_text":
			result[index] = inference.ContentPart{Kind: inference.ContentText, Text: part.Text}
		case contentTypeImageURL, "input_image":
			if part.ImageURL == nil || part.ImageURL.URL == "" {
				return nil, fmt.Errorf("content[%d].image_url.url is required", index)
			}
			result[index] = inference.ContentPart{Kind: inference.ContentImage, Image: &inference.Image{URL: part.ImageURL.URL, Detail: part.ImageURL.Detail}}
		case "input_audio":
			audio, err := decodeAudioPart(part.InputAudio, index)
			if err != nil {
				return nil, err
			}
			result[index] = inference.ContentPart{Kind: inference.ContentAudio, Audio: audio}
		case "file", "input_file":
			document, err := decodeFilePart(part.File, index)
			if err != nil {
				return nil, err
			}
			result[index] = inference.ContentPart{Kind: inference.ContentDocument, Document: document}
		case "video_url":
			video, err := decodeVideoPart(part.VideoURL, index)
			if err != nil {
				return nil, err
			}
			result[index] = inference.ContentPart{Kind: inference.ContentVideo, Video: video}
		default:
			return nil, fmt.Errorf("content[%d].type %q is not supported", index, part.Type)
		}
		if part.CacheControl != nil {
			result[index].CacheControl = part.CacheControl.Type
		}
	}
	return result, nil
}

// decodeAudioPart reads the inline audio shape. The data field is raw base64
// rather than a data URL, so the bytes decode here and the format stays with
// them. A route that refuses audio needs the decoded size, not a string.
func decodeAudioPart(wire *InputAudio, index int) (*inference.Audio, error) {
	if wire == nil || wire.Data == "" {
		return nil, fmt.Errorf("content[%d].input_audio.data is required", index)
	}
	if wire.Format == "" {
		return nil, fmt.Errorf("content[%d].input_audio.format is required", index)
	}
	data, err := base64.StdEncoding.DecodeString(wire.Data)
	if err != nil {
		return nil, fmt.Errorf("content[%d].input_audio.data must be base64: %w", index, err)
	}
	return &inference.Audio{Data: data, Format: wire.Format}, nil
}

// decodeFilePart reads the document shape. The file_data field already carries
// its media type inside a data URL, so the canonical URL holds it whole, the
// same way an image input keeps its own data URL.
//
// A part names its bytes once: either file_data carries them or file_id names
// a document this gateway stores. The conflict rule belongs to the canonical
// type, so this function decodes the shape and lets that type refuse it. The
// wrapping adds the wire path a caller can act on.
func decodeFilePart(wire *File, index int) (*inference.Document, error) {
	if wire == nil || (wire.FileData == "" && wire.FileID == "") {
		return nil, fmt.Errorf("content[%d].file needs file_data or file_id", index)
	}
	document := &inference.Document{
		URL:      wire.FileData,
		FileID:   wire.FileID,
		Filename: wire.Filename,
	}
	if err := document.Validate(); err != nil {
		return nil, fmt.Errorf("content[%d].file: %w", index, err)
	}
	return document, nil
}

// decodeVideoPart reads the video shape. A video arrives as a reference, so
// there is no inline arm to match the audio one above.
func decodeVideoPart(wire *VideoURL, index int) (*inference.Video, error) {
	if wire == nil || wire.URL == "" {
		return nil, fmt.Errorf("content[%d].video_url.url is required", index)
	}
	return &inference.Video{URL: wire.URL}, nil
}

func decodeTools(wire []Tool) ([]inference.Tool, error) {
	tools := make([]inference.Tool, len(wire))
	for index, tool := range wire {
		if tool.Type != functionToolType || tool.Function.Name == "" {
			return nil, fmt.Errorf("tools[%d] must name a function", index)
		}
		tools[index] = inference.Tool{
			Name: tool.Function.Name, Description: tool.Function.Description,
			Parameters: append(json.RawMessage(nil), tool.Function.Parameters...),
		}
	}
	return tools, nil
}

func decodeToolChoice(raw json.RawMessage) (inference.ToolChoice, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return inference.ToolChoice{}, nil
	}
	var mode string
	if err := json.Unmarshal(raw, &mode); err == nil {
		switch inference.ToolChoiceMode(mode) {
		case inference.ToolChoiceAuto, inference.ToolChoiceNone, inference.ToolChoiceRequired:
			return inference.ToolChoice{Mode: inference.ToolChoiceMode(mode)}, nil
		default:
			return inference.ToolChoice{}, fmt.Errorf("tool_choice %q is not supported", mode)
		}
	}
	var named struct {
		Type     string `json:"type"`
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	if err := json.Unmarshal(raw, &named); err != nil || named.Type != functionToolType || named.Function.Name == "" {
		return inference.ToolChoice{}, fmt.Errorf("tool_choice must name a function")
	}
	return inference.ToolChoice{Mode: inference.ToolChoiceNamed, Name: named.Function.Name}, nil
}

func decodeStop(raw json.RawMessage) ([]string, error) {
	if len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, nil
	}
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		return []string{single}, nil
	}
	var multiple []string
	if err := json.Unmarshal(raw, &multiple); err != nil {
		return nil, fmt.Errorf("stop must be a string or string array")
	}
	return multiple, nil
}

func decodeResponseFormat(wire *ResponseFormat) (inference.StructuredOutput, error) {
	if wire == nil || wire.Type == "" || wire.Type == contentTypeText {
		return inference.StructuredOutput{Format: inference.OutputText}, nil
	}
	switch wire.Type {
	case "json_object":
		return inference.StructuredOutput{Format: inference.OutputJSONObject}, nil
	case "json_schema":
		if wire.JSONSchema == nil || wire.JSONSchema.Name == "" || len(wire.JSONSchema.Schema) == 0 {
			return inference.StructuredOutput{}, fmt.Errorf("response_format.json_schema requires name and schema")
		}
		return inference.StructuredOutput{
			Format: inference.OutputJSONSchema, Name: wire.JSONSchema.Name,
			Description: wire.JSONSchema.Description, Schema: wire.JSONSchema.Schema, Strict: wire.JSONSchema.Strict,
		}, nil
	default:
		return inference.StructuredOutput{}, fmt.Errorf("response_format.type %q is not supported", wire.Type)
	}
}

func decodeEmbeddingInput(raw json.RawMessage) (inference.EmbeddingInput, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return inference.EmbeddingInput{}, fmt.Errorf("input is required")
	}
	var singleText string
	if err := json.Unmarshal(trimmed, &singleText); err == nil {
		return inference.EmbeddingInput{Texts: []string{singleText}}, nil
	}
	var texts []string
	if err := json.Unmarshal(trimmed, &texts); err == nil {
		return inference.EmbeddingInput{Texts: texts}, nil
	}
	var tokens []int
	if err := json.Unmarshal(trimmed, &tokens); err == nil {
		return inference.EmbeddingInput{TokenIDs: [][]int{tokens}}, nil
	}
	var tokenBatches [][]int
	if err := json.Unmarshal(trimmed, &tokenBatches); err == nil {
		return inference.EmbeddingInput{TokenIDs: tokenBatches}, nil
	}
	return inference.EmbeddingInput{}, fmt.Errorf("input must be text or token IDs")
}

func putExtension(target map[string]json.RawMessage, name string, value any) {
	if value == nil {
		return
	}
	raw, err := json.Marshal(value)
	if err == nil && string(raw) != "null" && string(raw) != "[]" {
		target[name] = raw
	}
}

func encodeToolCalls(calls []inference.ToolCall) []ToolCall {
	result := make([]ToolCall, len(calls))
	for index, call := range calls {
		result[index] = ToolCall{ID: call.ID, Type: functionToolType, Function: FunctionCall{Name: call.Name, Arguments: call.Arguments}}
	}
	return result
}

func encodeUsage(usage inference.Usage) Usage {
	result := Usage{PromptTokens: usage.InputTokens, CompletionTokens: usage.OutputTokens, TotalTokens: usage.TotalTokens}
	if usage.ReasoningTokens > 0 || usage.AudioOutputTokens > 0 {
		result.CompletionTokenDetails = &CompletionTokenDetails{
			ReasoningTokens: usage.ReasoningTokens,
			AudioTokens:     usage.AudioOutputTokens,
		}
	}
	if usage.AudioInputTokens > 0 {
		result.PromptTokenDetails = &PromptTokenDetails{AudioTokens: usage.AudioInputTokens}
	}
	return result
}

func encodeLogProbs(logProbs []inference.LogProb) *LogProbs {
	if len(logProbs) == 0 {
		return nil
	}
	result := &LogProbs{Content: make([]LogProb, len(logProbs))}
	for index, item := range logProbs {
		result.Content[index] = LogProb{Token: item.Token, LogProb: item.Value, Bytes: item.Bytes, TopLogProbs: make([]TopLogProb, len(item.Top))}
		for topIndex, top := range item.Top {
			result.Content[index].TopLogProbs[topIndex] = TopLogProb{Token: top.Token, LogProb: top.Value, Bytes: top.Bytes}
		}
	}
	return result
}

// decodeModalities reads the requested output modalities. An unknown word
// passes through as written: the route planner owns what a model can serve, and
// a codec that rejected a word here would answer a question it does not own.
func decodeModalities(wire []string) []inference.Modality {
	if len(wire) == 0 {
		return nil
	}
	modalities := make([]inference.Modality, len(wire))
	for index, name := range wire {
		modalities[index] = inference.Modality(name)
	}
	return modalities
}

func decodeAudioConfig(wire *AudioConfig) *inference.AudioOutput {
	if wire == nil {
		return nil
	}
	return &inference.AudioOutput{Voice: wire.Voice, Format: wire.Format}
}

// encodeGeneratedImages writes every image part of a message or a delta.
func encodeGeneratedImages(parts []inference.ContentPart) []GeneratedImage {
	var images []GeneratedImage
	for _, part := range parts {
		if part.Kind != inference.ContentImage || part.Image == nil {
			continue
		}
		images = append(images, GeneratedImage{
			Type: contentTypeImageURL, ImageURL: &ImageURL{URL: part.Image.URL, Detail: part.Image.Detail},
			Index: len(images),
		})
	}
	return images
}

// encodeGeneratedAudio writes the first audio part of a completed message. The
// transcript comes from the text part, which is where the canonical message
// holds the words the model spoke.
func encodeGeneratedAudio(parts []inference.ContentPart, transcript string) *GeneratedAudio {
	for _, part := range parts {
		if part.Kind != inference.ContentAudio || part.Audio == nil {
			continue
		}
		return &GeneratedAudio{
			Data:       base64.StdEncoding.EncodeToString(part.Audio.Data),
			Transcript: transcript, Format: part.Audio.Format,
		}
	}
	return nil
}

func encodeAudioChunk(chunk *inference.AudioChunk) *GeneratedAudio {
	if chunk == nil {
		return nil
	}
	return &GeneratedAudio{
		Data:       base64.StdEncoding.EncodeToString(chunk.Data),
		Transcript: chunk.Transcript,
	}
}

func messageText(message inference.Message) string {
	var builder strings.Builder
	for _, part := range message.Content {
		if part.Kind == inference.ContentText {
			builder.WriteString(part.Text)
		}
	}
	return builder.String()
}

func nullableString(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func responseModel(model, modelUsed string) string {
	if model != "" {
		return model
	}
	return modelUsed
}

func providerFromModel(model string) string {
	provider, _, found := strings.Cut(model, "/")
	if !found {
		return ""
	}
	return provider
}
