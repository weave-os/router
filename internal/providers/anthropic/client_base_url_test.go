package anthropic_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/anthropic"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProxy_TrimsTrailingSlashFromConfiguredBaseURL(t *testing.T) {
	tests := []struct {
		name       string
		baseSuffix string
		opts       []anthropic.Option
	}{
		{name: "unversioned base", baseSuffix: "/"},
		{name: "versioned gateway base", baseSuffix: "/v1/", opts: []anthropic.Option{anthropic.WithAuthScheme(anthropic.AuthBearer)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var (
				mu    sync.Mutex
				paths []string
			)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				paths = append(paths, r.URL.Path)
				mu.Unlock()
				if r.URL.Path != "/v1/messages" {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("content-type", "application/json")
				_, _ = w.Write([]byte(`{"type":"message","id":"msg_1"}`))
			}))
			defer upstream.Close()

			model := catalog.ModelIDClaudeHaiku45.String()
			c := anthropic.NewClient("test-key", upstream.URL+tt.baseSuffix, tt.opts...)
			prep := providers.PreparedRequest{
				Body:    []byte(`{"model":"` + model + `","messages":[{"role":"user","content":"hi"}]}`),
				Headers: make(http.Header),
			}
			clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
			rec := httptest.NewRecorder()

			err := c.Proxy(context.Background(), router.Decision{Model: model}, prep, rec, clientReq)

			require.NoError(t, err)
			assert.Equal(t, http.StatusOK, rec.Code)
			mu.Lock()
			defer mu.Unlock()
			require.NotEmpty(t, paths)
			assert.Equal(t, "/v1/messages", paths[len(paths)-1])
			for _, p := range paths {
				assert.NotContains(t, p, "//", "a trailing slash on the base URL must not produce an empty path segment")
			}
		})
	}
}
