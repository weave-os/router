package credentials_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/credentials"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
)

// A plan seat out of extra usage answers a plain "extra usage" 400. Only a
// known third-party client's turn reads that as a client refusal.
func TestAnthropicClientAppRefusedScopedToThirdPartyClients(t *testing.T) {
	outOfExtraUsage := &providers.UpstreamErrorResponse{
		Status: http.StatusBadRequest,
		Body:   []byte(`{"type":"error","error":{"type":"invalid_request_error","message":"You're out of extra usage."}}`),
	}
	for _, tc := range []struct {
		clientApp string
		want      bool
	}{
		{requestcontext.ClientAppOmp, true},
		{requestcontext.ClientAppOpencode, true},
		{requestcontext.ClientAppCodex, true},
		{requestcontext.ClientAppClaudeCode, false},
		{"custom-agent", false},
		{"", false},
	} {
		t.Run("client_app="+tc.clientApp, func(t *testing.T) {
			ctx := context.WithValue(context.Background(), requestcontext.ClientIdentityContextKey{}, requestcontext.ClientIdentity{ClientApp: tc.clientApp})
			assert.Equal(t, tc.want, credentials.AnthropicClientAppRefused(ctx, outOfExtraUsage))
		})
	}
}
