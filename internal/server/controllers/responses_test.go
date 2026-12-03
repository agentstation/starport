package controllers_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/agentstation/starport/internal/inference"
	"github.com/agentstation/starport/internal/proxy"
	"github.com/agentstation/starport/internal/server/controllers"
)

func TestResponsesControllerServesTheStatelessSubset(t *testing.T) {
	service := &mockProxy{chat: chatFixture()}
	controller := controllers.NewResponsesController(service)
	request := httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewBufferString(
		`{"model":"openai/gpt-4.1","input":"hello","max_output_tokens":100}`,
	))
	recorder := httptest.NewRecorder()

	controller.Create(recorder, request)

	require.Equal(t, http.StatusOK, recorder.Code)
	response := decodeJSON(t, recorder.Body.Bytes())
	require.Equal(t, "response", response["object"])
	require.Equal(t, "completed", response["status"])
	output := response["output"].([]any)
	require.Len(t, output, 1)
	message := output[0].(map[string]any)
	require.Equal(t, "message", message["type"])
	content := message["content"].([]any)[0].(map[string]any)
	require.Equal(t, "output_text", content["type"])
	require.Equal(t, "hello", content["text"])

	require.Equal(t, "openai/gpt-4.1", service.lastChat.Request.Model)
	require.Equal(t, 100, *service.lastChat.Request.Sampling.MaxTokens)
	require.Equal(t, "hello", service.lastChat.Request.Messages[0].Content[0].Text)
	require.Equal(t, "openai", service.lastChat.Protocol)
}

func TestResponsesControllerRefusesStoredStateWithTheNamedParam(t *testing.T) {
	controller := controllers.NewResponsesController(&mockProxy{})
	request := httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewBufferString(
		`{"model":"openai/gpt-4.1","input":"hello","previous_response_id":"resp_0"}`,
	))
	recorder := httptest.NewRecorder()

	controller.Create(recorder, request)

	require.Equal(t, http.StatusBadRequest, recorder.Code)
	body := recorder.Body.String()
	require.Contains(t, body, `"type":"invalid_request_error"`)
	require.Contains(t, body, `"param":"previous_response_id"`)
	require.Contains(t, body, "stores none")
}

func TestResponsesControllerStreamsTheNamedEventSequence(t *testing.T) {
	service := &mockProxy{stream: &eventStream{events: []inference.StreamEvent{
		{
			Kind: inference.StreamStart, ID: "resp_stream", CreatedUnix: 36,
			Model:  "openai/gpt-4.1",
			Deltas: []inference.ChoiceDelta{{Index: 0, Role: inference.RoleAssistant}},
		},
		{
			Kind: inference.StreamDelta, ID: "resp_stream",
			Deltas: []inference.ChoiceDelta{{Index: 0, Text: "hello"}},
		},
		{
			Kind: inference.StreamEnd, ID: "resp_stream",
			Deltas: []inference.ChoiceDelta{{Index: 0, FinishReason: "stop"}},
		},
	}}}
	controller := controllers.NewResponsesController(service)
	request := httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewBufferString(
		`{"model":"openai/gpt-4.1","input":"hello","stream":true}`,
	))
	recorder := httptest.NewRecorder()

	controller.Create(recorder, request)

	require.Equal(t, http.StatusOK, recorder.Code)
	require.Equal(t, "text/event-stream", recorder.Header().Get("Content-Type"))
	body := recorder.Body.String()
	require.Contains(t, body, "event: response.created\n")
	require.Contains(t, body, "event: response.output_text.delta\n")
	require.Contains(t, body, `"delta":"hello"`)
	require.Contains(t, body, "event: response.completed\n")
	require.NotContains(t, body, "[DONE]",
		"a Responses stream ends with its terminal event, not the chat marker")
}

func TestResponsesControllerEndsAFailedStreamWithResponseFailed(t *testing.T) {
	providerErr := errors.New("upstream reset with secret detail sk-provider")
	for _, test := range []struct {
		name   string
		stream proxy.ChatCompletionStreamResponse
	}{
		{"read error", &eventStream{events: []inference.StreamEvent{
			{Kind: inference.StreamStart, ID: "resp_fail", Model: "openai/gpt-4.1",
				Deltas: []inference.ChoiceDelta{{Index: 0, Role: inference.RoleAssistant}}},
			{Kind: inference.StreamDelta, ID: "resp_fail",
				Deltas: []inference.ChoiceDelta{{Index: 0, Text: "hello"}}},
		}, err: providerErr}},
		{"empty event", &emptyEventStream{eventStream{events: []inference.StreamEvent{
			{Kind: inference.StreamStart, ID: "resp_fail", Model: "openai/gpt-4.1",
				Deltas: []inference.ChoiceDelta{{Index: 0, Role: inference.RoleAssistant}}},
			{Kind: inference.StreamDelta, ID: "resp_fail",
				Deltas: []inference.ChoiceDelta{{Index: 0, Text: "hello"}}},
		}}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			controller := controllers.NewResponsesController(&mockProxy{stream: test.stream})
			request := httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewBufferString(
				`{"model":"openai/gpt-4.1","input":"hello","stream":true}`,
			))
			recorder := httptest.NewRecorder()

			controller.Create(recorder, request)

			require.Equal(t, http.StatusOK, recorder.Code)
			body := recorder.Body.String()
			require.Contains(t, body, `"delta":"hello"`)
			require.NotContains(t, body, "response.completed")
			require.NotContains(t, body, "sk-provider", "the failure event carries no provider detail")

			frames := responsesFrames(t, body)
			last := frames[len(frames)-1]
			require.Equal(t, "response.failed", last.event)
			for index, frame := range frames {
				require.Equal(t, index, frame.sequence, "event %q", frame.event)
			}
			var failed struct {
				Response struct {
					ID     string `json:"id"`
					Status string `json:"status"`
					Error  struct {
						Code    string `json:"code"`
						Message string `json:"message"`
					} `json:"error"`
				} `json:"response"`
			}
			require.NoError(t, json.Unmarshal([]byte(last.data), &failed))
			require.Equal(t, "resp_fail", failed.Response.ID)
			require.Equal(t, "failed", failed.Response.Status)
			require.Equal(t, "server_error", failed.Response.Error.Code)
			require.Equal(t, "Provider stream failed", failed.Response.Error.Message)
		})
	}
}

// emptyEventStream returns its events, then an empty event with no error.
type emptyEventStream struct{ eventStream }

func (s *emptyEventStream) Read() (*inference.StreamEvent, error) {
	if s.index >= len(s.events) {
		return nil, nil
	}
	return s.eventStream.Read()
}

type responsesFrame struct {
	event    string
	data     string
	sequence int
}

// responsesFrames splits a named-event SSE body into its frames and checks
// that each data payload names its own event type.
func responsesFrames(t *testing.T, body string) []responsesFrame {
	t.Helper()
	var frames []responsesFrame
	for _, block := range strings.Split(strings.TrimSpace(body), "\n\n") {
		lines := strings.Split(block, "\n")
		require.Len(t, lines, 2, "frame %q", block)
		event, ok := strings.CutPrefix(lines[0], "event: ")
		require.True(t, ok, "frame %q", block)
		data, ok := strings.CutPrefix(lines[1], "data: ")
		require.True(t, ok, "frame %q", block)
		var payload struct {
			Type           string `json:"type"`
			SequenceNumber int    `json:"sequence_number"`
		}
		require.NoError(t, json.Unmarshal([]byte(data), &payload))
		require.Equal(t, event, payload.Type)
		frames = append(frames, responsesFrame{event: event, data: data, sequence: payload.SequenceNumber})
	}
	require.NotEmpty(t, frames)
	return frames
}
