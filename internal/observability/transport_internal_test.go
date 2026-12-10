package observability

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestHasCredentialQuery(t *testing.T) {
	for _, raw := range []string{
		"https://example.com/v1?key=AIza-secret",
		"https://example.com/v1?api_key=secret",
		"https://example.com/v1?access_token=secret",
		"https://example.com/v1?X-Api-Key=secret",
	} {
		u, err := url.Parse(raw)
		assert.NoError(t, err)
		assert.True(t, hasCredentialQuery(&http.Request{URL: u}), raw)
	}
	for _, raw := range []string{
		"https://example.com/v1",
		"https://example.com/v1?alt=sse",
		"https://example.com/v1?model=gpt-5",
	} {
		u, err := url.Parse(raw)
		assert.NoError(t, err)
		assert.False(t, hasCredentialQuery(&http.Request{URL: u}), raw)
	}
	assert.False(t, hasCredentialQuery(nil))
}
