package ingress_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
)

func TestApplyCodexModelPassthrough(t *testing.T) {
	for _, tc := range []struct {
		name               string
		clientApp          string
		model              string
		presetPassthrough  bool
		catalogHeaderValue string
		want               bool
	}{
		{
			name:              "passthrough header keeps launched Codex model",
			clientApp:         requestcontext.ClientAppCodex,
			model:             "gpt-6.3-astra",
			presetPassthrough: true,
			want:              true,
		},
		{
			name:               "catalog header passes through launched Codex model without reinstall",
			clientApp:          requestcontext.ClientAppCodex,
			model:              "gpt-6.3-astra",
			catalogHeaderValue: "1",
			want:               true,
		},
		{
			name:               "weave-auto still routes with catalog header",
			clientApp:          requestcontext.ClientAppCodex,
			model:              string(router.ModelAutomatic),
			catalogHeaderValue: "1",
			want:               false,
		},
		{
			name:              "codex-auto-review still routes even with passthrough header",
			clientApp:         requestcontext.ClientAppCodex,
			model:             "codex-auto-review",
			presetPassthrough: true,
			want:              false,
		},
		{
			name:               "codex-auto-review still routes with catalog header",
			clientApp:          requestcontext.ClientAppCodex,
			model:              "codex-auto-review",
			catalogHeaderValue: "1",
			want:               false,
		},
		{
			name:              "gpt-daybreak automatic model still routes even with passthrough header",
			clientApp:         requestcontext.ClientAppCodex,
			model:             "gpt-daybreak-blue-latest",
			presetPassthrough: true,
			want:              false,
		},
		{
			name:      "legacy Codex install without passthrough or catalog header still routes",
			clientApp: requestcontext.ClientAppCodex,
			model:     "gpt-6.3-astra",
			want:      false,
		},
		{
			name:              "non-Codex client keeps generic passthrough for Codex-prefixed model names",
			clientApp:         requestcontext.ClientAppClaudeCode,
			model:             "gpt-daybreak-blue-latest",
			presetPassthrough: true,
			want:              true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := requestcontext.WithClientIdentity(context.Background(), requestcontext.ClientIdentity{ClientApp: tc.clientApp})
			if tc.presetPassthrough {
				ctx = auth.WithClientModelPassthrough(ctx)
			}
			header := make(http.Header)
			if tc.catalogHeaderValue != "" {
				header.Set(ingress.CodexModelCatalogHeader, tc.catalogHeaderValue)
			}
			got := ingress.ApplyCodexModelPassthrough(ctx, header, tc.model)
			assert.Equal(t, tc.want, auth.ClientModelPassthroughFrom(got))
			assert.Equal(t, tc.want, auth.RoutingPassthroughFrom(got))
		})
	}
}
