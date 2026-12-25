package providers_test

import (
	"testing"

	"weave-os/router/internal/providers"

	"github.com/stretchr/testify/assert"
)

func TestGatewayVersionMemoURLs(t *testing.T) {
	tests := []struct {
		name    string
		baseURL string
		suffix  string
		want    []string
	}{
		{
			name:    "versioned base needs no alternative",
			baseURL: "https://openrouter.ai/api/v1",
			suffix:  "/chat/completions",
			want:    []string{"https://openrouter.ai/api/v1/chat/completions"},
		},
		{
			name:    "unversioned base is probed one segment down",
			baseURL: "https://acct.snowflakecomputing.com/api/v2/cortex",
			suffix:  "/chat/completions",
			want: []string{
				"https://acct.snowflakecomputing.com/api/v2/cortex/chat/completions",
				"https://acct.snowflakecomputing.com/api/v2/cortex/v1/chat/completions",
			},
		},
		{
			name:    "versioned suffix needs no alternative on an unversioned base",
			baseURL: "https://acct.snowflakecomputing.com/api/v2/cortex",
			suffix:  "/v1/messages",
			want:    []string{"https://acct.snowflakecomputing.com/api/v2/cortex/v1/messages"},
		},
		{
			name:    "versioned suffix on a versioned base is probed without the duplicate",
			baseURL: "https://acct.snowflakecomputing.com/api/v2/cortex/v1",
			suffix:  "/v1/messages",
			want: []string{
				"https://acct.snowflakecomputing.com/api/v2/cortex/v1/v1/messages",
				"https://acct.snowflakecomputing.com/api/v2/cortex/v1/messages",
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var memo providers.GatewayVersionMemo
			assert.Equal(t, tc.want, memo.URLs(tc.baseURL, tc.suffix))
		})
	}
}

func TestGatewayVersionMemoLearn(t *testing.T) {
	const baseURL = "https://acct.snowflakecomputing.com/api/v2/cortex"
	const suffix = "/chat/completions"
	var memo providers.GatewayVersionMemo
	memo.Learn(baseURL, suffix, baseURL+"/v1"+suffix, nil)

	assert.Equal(t, []string{baseURL + "/v1" + suffix, baseURL + suffix}, memo.URLs(baseURL, suffix))
	assert.Equal(t, []string{baseURL + "/responses", baseURL + "/v1/responses"}, memo.URLs(baseURL, "/responses"))

	assert.Equal(t, []string{
		"https://other.example.com/gateway/chat/completions",
		"https://other.example.com/gateway/v1/chat/completions",
	}, memo.URLs("https://other.example.com/gateway", suffix))

	memo.Learn(baseURL, suffix, baseURL+suffix, nil)
	assert.Equal(t, []string{baseURL + suffix, baseURL + "/v1" + suffix}, memo.URLs(baseURL, suffix))
}
