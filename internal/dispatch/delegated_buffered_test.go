package dispatch_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/inference"
	"weave-os/router/internal/providers"
)

func TestScopedBufferedDispatchUsesSelectedBindingAlias(t *testing.T) {
	target := primary
	target.UpstreamID = "synthetic-configured-alias"
	ctx := auth.WithDelegatedSession(t.Context(), &auth.DelegatedSession{
		AllowedModels: map[string]struct{}{target.CatalogID: {}},
	})
	for _, tc := range []struct {
		name, wireModel string
		wantErr         error
	}{
		{"selected alias", target.UpstreamID, nil},
		{"another binding alias", backup.UpstreamID, dispatch.ErrTargetMismatch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &scopedUpstreamRecorder{}
			executor := newExecutor(t, map[string]providers.Client{target.Provider: client}, &recorder{})
			buffered := dispatch.Buffered{Prepare: func(ctx context.Context, _ dispatch.Attempt) (providers.PreparedRequest, *http.Request, error) {
				prep := providers.PreparedRequest{Body: []byte(`{"model":"` + tc.wireModel + `","input":"synthetic"}`)}
				return prep, httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", nil), nil
			}}
			_, err := executor.Run(ctx, inference.InvocationRequest{}, fakePlan{selected: target}, buffered.Transport())
			require.ErrorIs(t, err, tc.wantErr)
			if tc.wantErr != nil {
				require.Empty(t, client.prepared)
				return
			}
			require.Len(t, client.prepared, 1)
			require.JSONEq(t, `{"model":"synthetic-configured-alias","input":"synthetic"}`, string(client.prepared[0].Body))
		})
	}
}
