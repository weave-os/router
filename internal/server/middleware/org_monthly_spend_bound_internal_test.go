package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func boundForBody(t *testing.T, body string) int64 {
	t.Helper()
	gin.SetMode(gin.TestMode)
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(body))
	context, _ := gin.CreateTestContext(httptest.NewRecorder())
	context.Request = request
	return orgMonthlySpendBoundMicros(context)
}

// Regression: the admission bound read only max_tokens,
// max_completion_tokens and generationConfig.maxOutputTokens. The OpenAI
// Responses surface carries max_output_tokens, so a Responses request that
// asked for a large output budget reserved the catalog default instead and
// under-reserved by the difference.
func TestOrgMonthlySpendBound_ReadsEveryTokenField(t *testing.T) {
	for _, path := range []string{
		"max_tokens",
		"max_completion_tokens",
		"max_output_tokens",
	} {
		assert.Equal(t, int64(64000), int64(largestRequestedOutputTokens([]byte(`{"`+path+`":64000}`))), path)
	}
	assert.Equal(t, int64(64000), int64(largestRequestedOutputTokens([]byte(`{"generationConfig":{"maxOutputTokens":64000}}`))))
}

// Regression: the bound took the first token field it found. A request that
// carried both a small max_tokens and a larger max_completion_tokens was
// bounded by the smaller one, so the reservation under-covered the turn.
func TestOrgMonthlySpendBound_UsesLargestTokenField(t *testing.T) {
	both := largestRequestedOutputTokens([]byte(`{"max_tokens":16,"max_completion_tokens":64000}`))
	assert.Equal(t, 64000, both)
	mixed := largestRequestedOutputTokens([]byte(`{"max_tokens":16,"max_output_tokens":64000,"generationConfig":{"maxOutputTokens":128000}}`))
	assert.Equal(t, 128000, mixed)
}

// Regression: a request that asks for an absurd output budget must not
// reserve a vanishing amount. The bound has to stay positive and bounded.
func TestOrgMonthlySpendBound_HugeTokenFieldStaysPositive(t *testing.T) {
	bound := boundForBody(t, `{"model":"claude-sonnet-4-5","max_tokens":1000000000000000000}`)
	assert.Greater(t, bound, int64(1))
}

// Regression: a Responses request that asked for a large output budget
// reserved the same amount as the equivalent chat request. The bodies are
// padded to the same length so the input-token estimate is identical.
func TestOrgMonthlySpendBound_ResponsesBodyReservesLikeChatBody(t *testing.T) {
	responsesBody := `{"model":"claude-sonnet-4-5","max_output_tokens":64000,"pad":"` + strings.Repeat("a", 20) + `"}`
	chatBody := `{"model":"claude-sonnet-4-5","max_tokens":64000,"pad":"` + strings.Repeat("a", 27) + `"}`
	assert.Len(t, chatBody, len(responsesBody))
	responses := boundForBody(t, responsesBody)
	chat := boundForBody(t, chatBody)
	assert.Equal(t, chat, responses)
}
