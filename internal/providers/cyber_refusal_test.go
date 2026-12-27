package providers_test

import (
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/providers"
)

func TestContainsCyberPolicyRefusal(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   string
		want bool
	}{
		{
			name: "streamed error event",
			in:   `data: {"type":"error","message":"This content was flagged for possible cybersecurity risk. If this seems wrong, try rephrasing your request."}`,
			want: true,
		},
		{
			name: "streamed turn.failed event",
			in:   `data: {"type":"turn.failed","error":{"message":"This content was flagged for possible cybersecurity risk."}}`,
			want: true,
		},
		{
			name: "streamed response.failed event carrying the code only",
			in:   `data: {"type":"response.failed","response":{"status":"failed","error":{"code":"cyber_policy","message":"declined"}}}`,
			want: true,
		},
		{
			name: "non-streaming error body",
			in:   `{"error":{"message":"This content was flagged for possible cybersecurity risk.","type":"invalid_request_error","code":"cyber_policy"}}`,
			want: true,
		},
		{
			name: "server error",
			in:   `{"error":{"message":"The server had an error processing your request","code":"server_error"}}`,
			want: false,
		},
		{
			name: "unrelated content filter",
			in:   `{"error":{"message":"Your prompt was flagged by our safety system","code":"invalid_prompt"}}`,
			want: false,
		},
		{
			name: "model output discussing cybersecurity",
			in:   `data: {"type":"response.output_text.delta","delta":"cybersecurity risk assessments are"}`,
			want: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, providers.ContainsCyberPolicyRefusal([]byte(tc.in)))
		})
	}
}

// The refusal is an upstream failure, so it is only ever read from an error
// object or an error event: a served answer may quote the phrase or the code.
func TestContainsCyberPolicyRefusal_IgnoresModelOutput(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   string
	}{
		{
			name: "chat completion quoting the refusal",
			in:   `{"id":"chatcmpl_1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"The API answered: This content was FLAGGED for possible cybersecurity risk."},"finish_reason":"stop"}]}`,
		},
		{
			name: "chat stream delta quoting the refusal",
			in:   `data: {"id":"chatcmpl_1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"This content was flagged for possible cybersecurity risk."}}]}`,
		},
		{
			name: "streamed output_text.done quoting the refusal",
			in: "event: response.output_text.done\n" +
				`data: {"type":"response.output_text.done","item_id":"msg_1","output_index":0,"content_index":0,"text":"The error reads: this content was flagged for possible cybersecurity risk."}` + "\n\n",
		},
		{
			name: "streamed response.completed quoting the refusal",
			in:   `data: {"type":"response.completed","response":{"id":"resp_1","status":"completed","error":null,"instructions":"Explain the message \"flagged for possible cybersecurity risk\".","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"This Content Was Flagged For Possible Cybersecurity Risk."}]}]}}`,
		},
		{
			name: "responses body echoing a schema that names the code",
			in:   `{"id":"resp_1","status":"completed","error":null,"text":{"format":{"type":"json_schema","schema":{"type":"object","properties":{"code":{"enum":["cyber_policy"]}}}}},"output":[]}`,
		},
		{
			name: "overloaded response.failed echoing instructions that quote the refusal",
			in:   `data: {"type":"response.failed","response":{"id":"resp_1","status":"failed","error":{"code":"server_is_overloaded","message":"Our servers are currently overloaded."},"instructions":"When the API says \"flagged for possible cybersecurity risk\", rephrase."}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.False(t, providers.ContainsCyberPolicyRefusal([]byte(tc.in)))
		})
	}
}

func TestContainsCyberPolicyRefusal_MatchesErrorShapes(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   string
	}{
		{
			name: "error event nesting the message in an error object",
			in:   `data: {"type":"error","error":{"type":"invalid_request_error","message":"This content was flagged for possible cybersecurity risk."}}`,
		},
		{
			name: "chat stream error chunk",
			in:   `data: {"error":{"message":"This content was flagged for possible cybersecurity risk.","type":"invalid_request_error"}}`,
		},
		{
			name: "failed non-streaming responses body",
			in:   `{"id":"resp_1","status":"failed","error":{"code":"cyber_policy","message":"declined"},"output":[]}`,
		},
		{
			name: "refusal event after a preamble frame",
			in: "event: response.created\r\n" + `data: {"type":"response.created","response":{"id":"resp_1","status":"in_progress"}}` + "\r\n\r\n" +
				"event: error\r\n" + `data: {"type":"error","message":"This content was flagged for possible cybersecurity risk."}` + "\r\n\r\n",
		},
		{
			name: "gateway error wrapping the upstream body",
			in:   `{"error":{"message":"Provider returned error","code":400,"metadata":{"raw":"{\"error\":{\"message\":\"This content was flagged for possible cybersecurity risk.\"}}"}}}`,
		},
		{
			name: "frame labelled error carrying a bare message",
			in:   "event: error\n" + `data: {"message":"This content was flagged for possible cybersecurity risk.","code":"cyber_policy"}` + "\n\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.True(t, providers.ContainsCyberPolicyRefusal([]byte(tc.in)))
		})
	}
}

func TestIsUpstreamCyberPolicyRefusal(t *testing.T) {
	refusal := &providers.UpstreamErrorResponse{
		Status: http.StatusBadRequest,
		Body:   []byte(`{"error":{"code":"cyber_policy","message":"This content was flagged for possible cybersecurity risk."}}`),
	}
	assert.True(t, providers.IsUpstreamCyberPolicyRefusal(refusal))

	assert.False(t, providers.IsUpstreamCyberPolicyRefusal(&providers.UpstreamErrorResponse{
		Status: http.StatusTooManyRequests,
		Body:   []byte(`{"error":{"code":"rate_limit_exceeded"}}`),
	}))
	assert.False(t, providers.IsUpstreamCyberPolicyRefusal(errors.New("dial tcp: connection refused")))
	assert.False(t, providers.IsUpstreamCyberPolicyRefusal(nil))
}

// A failed Responses stream is buffered as its terminal event, which echoes the
// request's instructions next to the error that ended the turn.
func TestIsUpstreamCyberPolicyRefusal_ReadsTheFailedResponseError(t *testing.T) {
	failed := func(code, message string) *providers.UpstreamErrorResponse {
		return &providers.UpstreamErrorResponse{
			Status: http.StatusBadGateway,
			Body: []byte(`{"type":"response.failed","response":{"id":"resp_1","status":"failed","error":{"code":"` + code + `","message":"` + message + `"},` +
				`"instructions":"When the API says \"flagged for possible cybersecurity risk\", rephrase."}}`),
		}
	}

	assert.False(t, providers.IsUpstreamCyberPolicyRefusal(failed("server_is_overloaded", "Our servers are currently overloaded.")))
	assert.True(t, providers.IsUpstreamCyberPolicyRefusal(failed("cyber_policy", "declined")))
}

// The synthesized error stands in for a refusal seen on a 200 stream, so it has
// to classify as the refusal and stay out of the transport-retry path.
func TestCyberPolicyRefusalErrorRoundTrips(t *testing.T) {
	err := providers.CyberPolicyRefusalError()

	require.True(t, providers.IsUpstreamCyberPolicyRefusal(err))
	assert.Equal(t, http.StatusBadRequest, err.Status)
	assert.False(t, providers.IsRetryable(err))
	assert.Equal(t, providers.CyberPolicyRefusalMessage, providers.UpstreamErrorBodyMessage(err))
}
