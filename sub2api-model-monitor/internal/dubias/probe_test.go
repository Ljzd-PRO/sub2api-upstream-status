package dubias

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	lmfpd "github.com/Ikaleio/dubias/sdk/go"
)

func TestSupportedProtocolReplies(t *testing.T) {
	numbers := strings.Repeat("172 ", 90)
	challenge := lmfpd.Challenge{Prompt: "synthetic challenge", ExpectedCount: 100}
	frame := func(format string, args ...any) string { return "data: " + fmt.Sprintf(format, args...) + "\r\n\r\n" }
	for _, tc := range []struct {
		protocol, path, body string
		stream               bool
	}{
		{"responses", "/v1/responses", fmt.Sprintf(`{"id":"resp_1","model":"synthetic","status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":%q}]}]}`, numbers), false},
		{"responses", "/v1/responses", frame(`{"type":"response.created","response":{"id":"resp_1","model":"synthetic"}}`) + frame(`{"type":"response.output_text.delta","delta":%q}`, numbers) + frame(`{"type":"response.completed","response":{"status":"completed"}}`), true},
		{"chat_completions", "/v1/chat/completions", fmt.Sprintf(`{"id":"resp_1","model":"synthetic","choices":[{"message":{"content":%q},"finish_reason":"stop"}]}`, numbers), false},
		{"chat_completions", "/v1/chat/completions", frame(`{"id":"resp_1","model":"synthetic","choices":[{"delta":{"content":%q},"finish_reason":"stop"}]}`, numbers) + frame("[DONE]"), true},
		{"messages", "/v1/messages", fmt.Sprintf(`{"id":"resp_1","model":"synthetic","content":[{"type":"thinking","thinking":"invisible"},{"type":"text","text":%q}],"stop_reason":"end_turn"}`, numbers), false},
		{"messages", "/v1/messages", frame(`{"type":"message_start","message":{"id":"resp_1","model":"synthetic"}}`) + frame(`{"type":"content_block_delta","delta":{"type":"text_delta","text":%q}}`, numbers) + frame(`{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`) + frame(`{"type":"message_stop"}`), true},
		{"gemini", "/v1beta/models/synthetic:generateContent", fmt.Sprintf(`{"responseId":"resp_1","modelVersion":"synthetic","candidates":[{"content":{"parts":[{"thought":true,"text":"private"},{"text":%q}]},"finishReason":"STOP"}]}`, numbers), false},
		{"gemini", "/v1beta/models/synthetic:streamGenerateContent", frame(`{"responseId":"resp_1","modelVersion":"synthetic","candidates":[{"content":{"parts":[{"text":%q}]},"finishReason":"STOP"}]}`, numbers), true},
	} {
		name := fmt.Sprintf("%s/stream=%t", tc.protocol, tc.stream)
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.Path != tc.path {
					t.Errorf("unexpected probe %s %s", r.Method, r.URL.Path)
				}
				data, _ := io.ReadAll(r.Body)
				if !json.Valid(data) || !strings.Contains(string(data), challenge.Prompt) {
					t.Errorf("challenge missing from SDK request")
				}
				if tc.stream {
					w.Header().Set("Content-Type", "text/event-stream")
				} else {
					w.Header().Set("Content-Type", "application/json; charset=utf-8")
				}
				w.Header().Set("x-request-id", "gateway-1")
				w.Header().Set("X-Client-Request-ID", "server-generated-id")
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			sample, err := Collect(context.Background(), server.Client(), Config{BaseURL: server.URL, Model: "synthetic", APIKey: "probe", Protocol: tc.protocol, Stream: tc.stream}, challenge)
			if err != nil || sample.ClientRequestID != "server-generated-id" || sample.Text != numbers || sample.Count != 90 || sample.ResponseModel != "synthetic" || sample.ResponseID != "resp_1" || !slices.Equal(sample.RequestIDs, []string{"gateway-1", "resp_1"}) {
				t.Fatalf("sample count=%d ids=%v model=%s err=%v", sample.Count, sample.RequestIDs, sample.ResponseModel, err)
			}
		})
	}
}

func TestFailsClosed(t *testing.T) {
	numbers := strings.Repeat("99 ", 100)
	for _, tc := range []struct {
		name, ct, body string
		status         int
	}{
		{"truncated_stream", "text/event-stream", fmt.Sprintf("data: {\"type\":\"response.output_text.delta\",\"delta\":%q}\n\n", numbers), 200},
		{"length", "application/json", fmt.Sprintf(`{"status":"incomplete","output_text":%q}`, numbers), 200},
		{"too_few", "application/json", `{"status":"completed","output_text":"1 2"}`, 200},
		{"oversize", "application/json", strings.Repeat("a", maxResponse+1), 200},
		{"upstream_secret", "application/json", `{"error":"sensitive-error-text"}`, 429},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", tc.ct)
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			s, err := Collect(context.Background(), server.Client(), Config{BaseURL: server.URL, APIKey: "probe", Model: "synthetic", Stream: true}, lmfpd.Challenge{ExpectedCount: 100, Prompt: "test"})
			if err == nil || s.HTTPStatus != tc.status || strings.Contains(err.Error(), "sensitive") {
				t.Fatalf("got status=%d err=%v", s.HTTPStatus, err)
			}
		})
	}
}
func TestFullStreamDeadline(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, ": keepalive\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()
	_, err := Collect(context.Background(), server.Client(), Config{BaseURL: server.URL, APIKey: "probe", Model: "synthetic", Stream: true, Timeout: 100 * time.Millisecond}, lmfpd.Challenge{Prompt: "test", ExpectedCount: 100})
	if err != context.DeadlineExceeded {
		t.Fatalf("got %v", err)
	}
}
