package analytics_test

import (
	"context"
	"testing"

	"weave-os/router/internal/analytics"
	"weave-os/router/internal/internalauth"

	"github.com/stretchr/testify/require"
)

func TestUsageServiceRejectsCrossTenantCallerScope(t *testing.T) {
	svc := analytics.NewUsageService(nil, nil)
	ctx := internalauth.WithCaller(context.Background(), internalauth.Caller{Scope: internalauth.Scope{OrganizationID: "org-a"}})
	_, err := svc.Usage(ctx, analytics.UsageQuery{OrganizationID: "org-b"})
	require.ErrorIs(t, err, internalauth.ErrTenantScopeRejected)
}
