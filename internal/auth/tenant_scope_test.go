package auth_test

import (
	"context"
	"testing"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/internalauth"

	"github.com/stretchr/testify/require"
)

func TestServiceMethodsRejectCrossTenantCallerScope(t *testing.T) {
	svc := auth.NewService(nil, nil, nil, nil, auth.NoOpAPIKeyCache{}, nil, time.Now)
	ctx := internalauth.WithCaller(context.Background(), internalauth.Caller{Scope: internalauth.Scope{
		InstallationID: "11111111-1111-1111-1111-111111111111",
		SubscriberID:   "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa",
	}})

	require.ErrorIs(t, svc.SetInstallationRouteRequestsPerMinute(ctx, "22222222-2222-2222-2222-222222222222", nil), internalauth.ErrTenantScopeRejected)
	_, _, err := svc.RegisterSessionIssuer(ctx, "22222222-2222-2222-2222-222222222222", nil, []byte(`{}`))
	require.ErrorIs(t, err, internalauth.ErrTenantScopeRejected)
	require.ErrorIs(t, svc.RevokeSessionIssuer(ctx, "22222222-2222-2222-2222-222222222222", "kid"), internalauth.ErrTenantScopeRejected)
	_, err = svc.ListSubscriptionAccounts(ctx, auth.SubscriptionOwner{SubscriberID: "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"})
	require.ErrorIs(t, err, internalauth.ErrTenantScopeRejected)
}

func TestServiceRejectsOrganizationOnlyCallerForSubscriptionOwner(t *testing.T) {
	svc := auth.NewService(nil, nil, nil, nil, auth.NoOpAPIKeyCache{}, nil, time.Now)
	ctx := internalauth.WithCaller(context.Background(), internalauth.Caller{Scope: internalauth.Scope{OrganizationID: "org-a"}})
	_, err := svc.SubscriberEnrollmentOwner(ctx, "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	require.ErrorIs(t, err, internalauth.ErrTenantScopeRejected)
}
