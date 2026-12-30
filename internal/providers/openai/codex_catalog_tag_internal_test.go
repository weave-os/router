package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
)

func TestCodexRepliesHideAnotherAccountsCatalogTag(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusBadRequest} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if serveSyntheticCodexQuota(w, r) {
				return
			}
			w.Header().Set(providers.CodexCatalogETagHeader, `W/"seat"`)
			w.WriteHeader(status)
			if status == http.StatusOK {
				_, _ = io.WriteString(w, `{"status":"completed","output":[]}`)
				return
			}
			_, _ = io.WriteString(w, `{}`)
		}))
		t.Cleanup(server.Close)
		client := NewClient("", server.URL)
		client.SetCodexBaseURL(server.URL)
		ctx := requestcontext.WithCredentials(t.Context(), &requestcontext.Credentials{APIKey: []byte("seat-token"), AccountID: []byte("seat"), OAuth: true})
		inbound := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", http.NoBody)
		inbound.Header.Set("Authorization", "Bearer caller-token")
		inbound.Header.Set(requestcontext.ChatGPTAccountIDHeader, "caller")

		image := httptest.NewRecorder()
		_ = client.ForwardCodexImageRequest(ctx, "generations", []byte(`{"prompt":"synthetic"}`), inbound.Header, image)
		assert.Equal(t, `W/"refresh"`, image.Header().Get(providers.CodexCatalogETagHeader), "image reply %d", status)

		turn := httptest.NewRecorder()
		err := client.Proxy(ctx, router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-6-sol"}, providers.PreparedRequest{Body: []byte(`{"model":"gpt-6-sol","input":"synthetic"}`), Endpoint: providers.EndpointResponses}, turn, inbound)
		headers := turn.Header()
		if status >= http.StatusBadRequest {
			var upstream *providers.UpstreamErrorResponse
			require.ErrorAs(t, err, &upstream)
			headers = upstream.Headers
		}
		assert.Equal(t, `W/"refresh"`, headers.Get(providers.CodexCatalogETagHeader), "turn reply %d", status)
	}
}
