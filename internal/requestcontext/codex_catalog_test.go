package requestcontext_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
)

func TestScopeCodexCatalogHint(t *testing.T) {
	login := func(token, account string) http.Header {
		return http.Header{"Authorization": {"Bearer " + token}, http.CanonicalHeaderKey(requestcontext.ChatGPTAccountIDHeader): {account}}
	}
	revised := requestcontext.WithCodexCatalogRevision(context.Background(), "r1")
	served := &requestcontext.Credentials{APIKey: []byte("caller-token"), AccountID: []byte("caller"), OAuth: true}
	for _, tc := range []struct {
		name, etag string
		ctx        context.Context
		served     *requestcontext.Credentials
		inbound    http.Header
		want       string
	}{
		{"own login", `W/"v1"`, revised, served, login("caller-token", "caller"), `W/"v1.r1"`},
		{"native revision", `W/"v1"`, requestcontext.WithCodexCatalogRevision(context.Background(), ""), served, login("caller-token", "caller"), `W/"v1"`},
		{"other account", `W/"v1"`, revised, served, login("caller-token", "other"), `W/"refresh"`},
		{"other user of the account", `W/"v1"`, revised, served, login("other-token", "caller"), `W/"refresh"`},
		{"no caller login", `W/"v1"`, revised, served, http.Header{}, `W/"refresh"`},
		{"deployment key", `W/"v1"`, revised, nil, login("caller-token", "caller"), `W/"refresh"`},
		{"unknown revision", `W/"v1"`, context.Background(), served, login("caller-token", "caller"), `W/"refresh"`},
		{"malformed tag", `v1`, revised, served, login("caller-token", "caller"), `W/"refresh"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := http.Header{}
			upstream.Set(providers.CodexCatalogETagHeader, tc.etag)
			upstream.Set("X-Codex-Plan-Type", "pro")
			requestcontext.ScopeCodexCatalogHint(requestcontext.WithCredentials(tc.ctx, tc.served), upstream, tc.inbound)
			assert.Equal(t, tc.want, upstream.Get(providers.CodexCatalogETagHeader))
			assert.Equal(t, "pro", upstream.Get("X-Codex-Plan-Type"))
		})
	}
}
