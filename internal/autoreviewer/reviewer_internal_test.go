package autoreviewer

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/autoreview"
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
