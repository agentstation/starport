package controllers

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/agentstation/starport/internal/inference"
	"github.com/agentstation/starport/internal/protocol/openai"
	"github.com/agentstation/starport/internal/protocol/openrouter"
	"github.com/agentstation/starport/internal/proxy"
	"github.com/agentstation/starport/internal/server/requestctx"
)

// ChatController handles chat completion endpoints
type ChatController struct {
	*BaseHandler
}

// NewChatController creates a new chat controller
func NewChatController(service proxy.Proxy) *ChatController {
	return newChatController(service, ProtocolOpenAI)
}

// NewOpenRouterChatController creates an OpenRouter chat controller.
func NewOpenRouterChatController(service proxy.Proxy) *ChatController {
	return newChatController(service, ProtocolOpenRouter)
}

func newChatController(service proxy.Proxy, protocol Protocol) *ChatController {
	return &ChatController{
		BaseHandler: NewProtocolBaseHandler(service, protocol),
	}
}

// Create handles POST /v1/chat/completions and /api/v1/chat/completions
func (h *ChatController) Create(w http.ResponseWriter, r *http.Request) {
	req, unenforced, err := h.decodeRequest(r)
	if err != nil {
		h.writeBodyRefusal(w, err)
		return
	}
	if len(unenforced) > 0 {
		// Documented provider fields Starport accepts but cannot yet enforce
		// are reported loudly instead of silently dropped.
		w.Header().Set("X-Starport-Unenforced-Provider-Fields", strings.Join(unenforced, ","))
	}

	// Add context from HTTP request
	ctx := r.Context()
	req.APIKey = h.getAPIKey(ctx)
	req.AccountID = h.getAccountID(ctx)
	req.KeyID = h.getAPIKeyID(ctx)
	req.TeamID = h.getTeamID(ctx)
	req.APIKeyConfig, err = h.getAPIKeyRoutingConfig(ctx)
	if err != nil {
		h.writeCredentialStrategyError(w, err)
		return
	}
	req.RequestID = h.getRequestID(ctx)
	req.Protocol = string(h.protocol)
	req.SemanticCache = semanticCacheRequested(r)

	// Measure the latency the gateway adds; route attempts mark their
	// upstream waits on the same timer.
	r = r.WithContext(proxy.StartOverhead(ctx))

	// Handle streaming vs non-streaming
	if req.Request.Stream {
		h.handleStream(w, r, req)
	} else {
		h.handleNonStream(w, r, req)
	}
}

// setOverheadHeader states the gateway-added milliseconds measured so
// far. It runs before the response status is written.
func setOverheadHeader(w http.ResponseWriter, r *http.Request) {
	if overheadMS, ok := proxy.OverheadMS(r.Context()); ok {
		w.Header().Set(proxy.OverheadHeader, strconv.FormatInt(overheadMS, 10))
	}
}

func (h *ChatController) decodeRequest(r *http.Request) (*proxy.ChatCompletionRequest, []string, error) {
	if h.protocol == ProtocolOpenRouter {
		decoded, err := openrouter.DecodeChat(r.Body)
		if err != nil {
			return nil, nil, err
		}
		request := &proxy.ChatCompletionRequest{Request: decoded.Inference, Route: decoded.Route, Preset: decoded.Preset}
		if decoded.Provider != nil {
			allowFallback := true
			if decoded.Provider.AllowFallbacks != nil {
				allowFallback = *decoded.Provider.AllowFallbacks
			}
			request.Provider = &proxy.ProviderPreferences{
				Order:         append([]string(nil), decoded.Provider.Order...),
				Only:          append([]string(nil), decoded.Provider.Only...),
				Ignore:        append([]string(nil), decoded.Provider.Ignore...),
				AllowFallback: allowFallback,
				Sort:          decoded.Provider.Sort,
			}
			if decoded.Provider.MaxPrice != nil {
				request.Provider.MaxPromptPricePer1M = decoded.Provider.MaxPrice.Prompt
				request.Provider.MaxCompletionPricePer1M = decoded.Provider.MaxPrice.Completion
			}
		}
		return request, decoded.UnenforcedProviderFields, nil
	}
	decoded, err := openai.DecodeChat(r.Body)
	if err != nil {
		return nil, nil, err
	}
	return &proxy.ChatCompletionRequest{Request: decoded}, nil, nil
}

// handleNonStream handles non-streaming chat completions
func (h *ChatController) handleNonStream(w http.ResponseWriter, r *http.Request, req *proxy.ChatCompletionRequest) {
	// Check If-None-Match header for conditional request
	ifNoneMatch := r.Header.Get("If-None-Match")

	// Process the request
	resp, err := h.service.ProcessChatCompletion(r.Context(), req)
	setOverheadHeader(w, r)
	if err != nil {
		h.logError(r.Context(), err, "chat completion failed")
		h.writeError(w, err)
		return
	}

	// Set cache headers from response
	if resp.CacheStatus != "" {
		w.Header().Set("X-Cache", resp.CacheStatus)
		if resp.CacheStatus == proxy.CacheStatusHit && resp.CacheAge > 0 {
			w.Header().Set("X-Cache-Age", fmt.Sprintf("%d", resp.CacheAge))
		}
		if resp.CacheSimilarity > 0 {
			w.Header().Set("X-Cache-Similarity", strconv.FormatFloat(resp.CacheSimilarity, 'f', 4, 64))
		}
	}

	// Set ETag header
	if resp.ETag != "" {
		w.Header().Set("ETag", resp.ETag)

		// Check for 304 Not Modified
		if ifNoneMatch != "" && ifNoneMatch == resp.ETag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}

	// Set cache pricing headers if available
	// A part that Starport could not measure has no header, rather than a
	// zero that reads as a measurement.
	if resp.CacheCost != nil {
		for _, header := range []struct {
			name    string
			nanoUSD *int64
		}{
			{"X-Cache-Write-Cost", resp.CacheCost.WriteNanoUSD},
			{"X-Cache-Read-Cost", resp.CacheCost.ReadNanoUSD},
			{"X-Cache-Total-Cost", resp.CacheCost.TotalNanoUSD},
		} {
			if header.nanoUSD != nil && *header.nanoUSD >= 0 {
				w.Header().Set(header.name, cacheCostHeader(*header.nanoUSD))
			}
		}
	}

	if err := h.writeChatResponse(w, resp.Response); err != nil {
		h.logError(r.Context(), err, "failed to write response")
	}
}

func (h *ChatController) writeChatResponse(w http.ResponseWriter, response inference.ChatResponse) error {
	if h.protocol == ProtocolOpenRouter {
		return openrouter.WriteJSON(w, http.StatusOK, openrouter.EncodeChat(response))
	}
	return openai.WriteJSON(w, http.StatusOK, openai.EncodeChat(response))
}

// handleStream handles streaming chat completions
func (h *ChatController) handleStream(w http.ResponseWriter, r *http.Request, req *proxy.ChatCompletionRequest) {
	// Process the streaming request
	stream, err := h.service.ProcessChatCompletionStream(r.Context(), req)
	setOverheadHeader(w, r)
	if err != nil {
		h.logError(r.Context(), err, "chat stream failed")
		h.writeError(w, err)
		return
	}
	defer func() { _ = stream.Close() }()
	// Read the first event before headers so cache permission refusals keep their HTTP status.
	firstEvent, firstErr := stream.Read()
	if firstErr != nil && firstErr != io.EOF {
		h.logError(r.Context(), firstErr, "chat stream admission failed")
		h.writeError(w, firstErr)
		return
	}

	// http.Server.WriteTimeout applies to the whole response by default, and
	// the request timing bound applies to the whole request. A committed stream
	// releases both, so a healthy long-running stream is never cut off.
	requestctx.ReleaseTimeout(r.Context())
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})

	// Check if stream provides cache status
	if cacheProvider, ok := stream.(proxy.CacheStatusProvider); ok {
		if cacheStatus := cacheProvider.GetCacheStatus(); cacheStatus != "" {
			w.Header().Set("X-Cache", cacheStatus)
			// Also set cache age if it's a hit
			if cacheStatus == "HIT" {
				if cacheAge := cacheProvider.GetCacheAge(); cacheAge > 0 {
					w.Header().Set("X-Cache-Age", fmt.Sprintf("%d", cacheAge))
				}
			}
		}
	}
	if provider, ok := stream.(proxy.CacheSimilarityProvider); ok {
		if similarity := provider.GetCacheSimilarity(); similarity > 0 {
			w.Header().Set("X-Cache-Similarity", strconv.FormatFloat(similarity, 'f', 4, 64))
		}
	}

	// Set SSE headers
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no") // Disable nginx buffering

	// Flush headers
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}

	var lastEvent inference.StreamEvent
	for event, err := firstEvent, firstErr; ; event, err = stream.Read() {
		if err == io.EOF {
			// End of stream
			_, _ = fmt.Fprintf(w, "data: [DONE]\n\n")
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			break
		}

		if err != nil {
			h.logError(r.Context(), err, "stream read error")
			if h.protocol == ProtocolOpenRouter {
				h.writeOpenRouterStreamError(w, lastEvent)
			}
			break
		}
		if event == nil {
			err = io.ErrUnexpectedEOF
			h.logError(r.Context(), err, "stream returned an empty event")
			if h.protocol == ProtocolOpenRouter {
				h.writeOpenRouterStreamError(w, lastEvent)
			}
			break
		}
		lastEvent = event.Clone()

		data, err := h.encodeStreamEvent(*event)
		if err != nil {
			h.logError(r.Context(), err, "failed to marshal chunk")
			continue
		}

		_, _ = fmt.Fprintf(w, "data: %s\n\n", data)

		// Flush after each chunk
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
	}
}

func (h *ChatController) encodeStreamEvent(event inference.StreamEvent) ([]byte, error) {
	if h.protocol == ProtocolOpenRouter {
		return json.Marshal(openrouter.EncodeStream(event))
	}
	return json.Marshal(openai.EncodeStream(event))
}

// semanticCacheRequested reads the per-request similarity opt-in. The
// deployment flag alone never turns the layer on for a caller.
func semanticCacheRequested(r *http.Request) bool {
	value := strings.TrimSpace(r.Header.Get("X-Semantic-Cache"))
	return value == "1" || strings.EqualFold(value, "true")
}

func (h *ChatController) writeOpenRouterStreamError(w http.ResponseWriter, event inference.StreamEvent) {
	chunk := openrouter.EncodeStreamError(event, http.StatusBadGateway, "Provider stream failed", map[string]any{
		openRouterErrorTypeField: errorTypeProvider,
	})
	data, err := json.Marshal(chunk)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
}

// cacheCostHeader writes a nanoUSD cost as USD with six decimals. It rounds
// upward to the next whole microUSD, so a cost above zero never reads as zero.
// The arithmetic is on integers, so no float rounding changes the figure.
func cacheCostHeader(nanoUSD int64) string {
	microUSD := nanoUSD / 1_000
	if nanoUSD%1_000 != 0 {
		microUSD++
	}
	return fmt.Sprintf("%d.%06d", microUSD/1_000_000, microUSD%1_000_000)
}
