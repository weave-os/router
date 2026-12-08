package autoreviewer

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/autoreview"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
)

func TestParseReviewReadsVerdictsAndCost(t *testing.T) {
	review, err := parseReview([]byte(`{"choices":[{"finish_reason":"stop","message":{"content":"{\"verdicts\":{\"t1\":{\"flagged\":true,\"explanation\":\"Reads a key.\"}}}"}}],"usage":{"prompt_tokens":100,"completion_tokens":20,"cost":0.0001}}`))
	require.NoError(t, err)
	assert.Equal(t, map[string]autoreview.Verdict{"t1": {Flagged: true, Explanation: "Reads a key."}}, review.Verdicts)
	assert.True(t, review.CostKnown)
	assert.InDelta(t, 0.0001, review.CostUSD, 1e-12)
}

func TestParseReviewRejectsIncompleteReplies(t *testing.T) {
	for _, body := range []string{
		`not json`,
		`{"choices":[]}`,
		`{"choices":[{"finish_reason":"length","message":{"content":"{\"verdicts\":{}}"}}]}`,
		`{"choices":[{"finish_reason":"stop","message":{"content":"I cannot help"}}]}`,
	} {
		_, err := parseReview([]byte(body))
		assert.Error(t, err, body)
	}
}

func TestNewRequiresItsDependencies(t *testing.T) {
	_, err := New(nil, nil, "key", "https://example.invalid")
	assert.Error(t, err)
}

func TestParseMessagesReviewReadsVerdictsAndCost(t *testing.T) {
	review, err := parseMessagesReview([]byte(`{"stop_reason":"end_turn","content":[{"type":"text","text":"{\"verdicts\":{\"call_1\":{\"flagged\":false,\"explanation\":\"Lists files.\"}}}"}],"usage":{"input_tokens":1000,"output_tokens":20}}`))
	require.NoError(t, err)
	assert.Equal(t, map[string]autoreview.Verdict{"call_1": {Explanation: "Lists files."}}, review.Verdicts)
	assert.True(t, review.CostKnown)
	assert.Positive(t, review.CostUSD)
}

func TestParseMessagesReviewRejectsIncompleteReplies(t *testing.T) {
	for _, body := range []string{
		`not json`,
		`{"stop_reason":"max_tokens","content":[{"type":"text","text":"{\"verdicts\":{}}"}]}`,
		`{"stop_reason":"end_turn","content":[{"type":"text","text":"I cannot help"}]}`,
	} {
		_, err := parseMessagesReview([]byte(body))
		assert.Error(t, err, body)
	}
}

func TestLaneCredentialsNeverLendWeavesKeyOutsideTheFireworksLane(t *testing.T) {
	customer := &requestcontext.Credentials{APIKey: []byte("synthetic-customer-key"), Source: requestcontext.SourceBYOK}
	withKey := &Reviewer{fireworksKey: "synthetic-weave-key", baseURL: "https://fireworks.invalid"}
	creds, err := withKey.laneCredentials(autoreview.Lane{Provider: providers.ProviderFireworks})
	require.NoError(t, err)
	assert.Equal(t, "synthetic-weave-key", string(creds.APIKey))
	creds, err = withKey.laneCredentials(autoreview.Lane{Provider: providers.ProviderAnthropic, Credentials: customer})
	require.NoError(t, err)
	assert.Same(t, customer, creds)
	for _, lane := range []autoreview.Lane{
		{Provider: providers.ProviderAnthropic},
		{Provider: providers.ProviderOpenAI, Credentials: customer},
		{},
	} {
		_, err := withKey.laneCredentials(lane)
		require.Error(t, err, lane.Provider)
	}
	_, err = (&Reviewer{}).laneCredentials(autoreview.Lane{Provider: providers.ProviderFireworks})
	assert.Error(t, err, "no platform key means no Fireworks lane")
}

func TestPrepareReviewCallSpeaksEachLanesProtocol(t *testing.T) {
	_, upstream, err := prepareReviewCall(t.Context(), inference.Target{Provider: providers.ProviderAnthropic, UpstreamID: "claude-haiku-5-5"}, "classify", 2048)
	require.NoError(t, err)
	assert.Equal(t, "/v1/messages", upstream.URL.Path)
	_, upstream, err = prepareReviewCall(t.Context(), inference.Target{Provider: providers.ProviderFireworks, UpstreamID: "accounts/fireworks/models/deepseek-v4p1-flash"}, "classify", 2048)
	require.NoError(t, err)
	assert.Equal(t, "/v1/chat/completions", upstream.URL.Path)
}
