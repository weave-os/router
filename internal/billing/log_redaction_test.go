package billing_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"
	"weave-os/router/internal/billing"
	"weave-os/router/internal/observability"
)

func TestSpendLogRedaction(t *testing.T) {
	svc := billing.NewService(&fakeRepo{userMonthErr: errors.New("database unavailable")})
	for _, org := range []string{"org-123", "rk_syntheticPrivateValue123"} {
		t.Run(org, func(t *testing.T) {
			var out bytes.Buffer
			ctx := observability.WithLogger(context.Background(), slog.New(slog.NewTextHandler(&out, nil)))
			_, err := billing.CheckUserMonthlySpendLimit(ctx, svc, org, "user-1", nil)
			require.ErrorIs(t, err, billing.ErrSpendLimitCheckUnavailable)
			require.Contains(t, out.String(), `level=ERROR msg="User monthly spend-limit check failed; refusing request" err="database unavailable"`)
			want := org
			if org != "org-123" {
				want = "[REDACTED]"
			}
			require.Contains(t, out.String(), "organization_id="+want+" router_user_id=user-1")
		})
	}
}
