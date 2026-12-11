package internalauth_test

import (
	"context"
	"testing"

	"weave-os/router/internal/internalauth"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAuthorizeHelpers(t *testing.T) {
	tenant := internalauth.Caller{Scope: internalauth.Scope{
		InstallationID: "11111111-1111-1111-1111-111111111111",
		SubscriberID:   "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa",
		OrganizationID: "org-a",
	}}
	admin := internalauth.Caller{Scope: internalauth.Scope{Admin: true}}
	ctx := internalauth.WithCaller(context.Background(), tenant)
	adminCtx := internalauth.WithCaller(context.Background(), admin)

	assert.NoError(t, internalauth.AuthorizeInstallation(ctx, tenant.Scope.InstallationID))
	assert.ErrorIs(t, internalauth.AuthorizeInstallation(ctx, "22222222-2222-2222-2222-222222222222"), internalauth.ErrTenantScopeRejected)
	assert.ErrorIs(t, internalauth.AuthorizeInstallation(ctx, ""), internalauth.ErrTenantScopeRejected)
	assert.ErrorIs(t, internalauth.AuthorizeSubscriber(ctx, "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"), internalauth.ErrTenantScopeRejected)
	assert.ErrorIs(t, internalauth.AuthorizeOrganization(ctx, "org-b"), internalauth.ErrTenantScopeRejected)
	assert.NoError(t, internalauth.AuthorizeInstallation(adminCtx, "22222222-2222-2222-2222-222222222222"))
	assert.NoError(t, internalauth.AuthorizeSubscriber(adminCtx, "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"))

	trustedInProcess := context.Background()
	assert.NoError(t, internalauth.AuthorizeInstallation(trustedInProcess, "22222222-2222-2222-2222-222222222222"))
}

func TestParseRejectsInvalidConfiguration(t *testing.T) {
	for name, raw := range map[string]string{
		"unknown field":     `{"unknown":true}`,
		"duplicate token":   `{"scoped":[{"token":"t","installation_id":"11111111-1111-1111-1111-111111111111"},{"token":"t","subscriber_id":"aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"}]}`,
		"empty token":       `{"scoped":[{"token":"","installation_id":"11111111-1111-1111-1111-111111111111"}]}`,
		"no tenant binding": `{"scoped":[{"token":"t"}]}`,
		"malformed uuid":    `{"scoped":[{"token":"t","installation_id":"not-a-uuid"}]}`,
		"admin with tenant": `{"admin":[{"token":"t","installation_id":"11111111-1111-1111-1111-111111111111"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := internalauth.Parse(raw, "", "")
			require.Error(t, err)
		})
	}
}

func TestParseAcceptsScopedAndAdminCallers(t *testing.T) {
	raw := `{"scoped":[{"token":"t","installation_id":"11111111-1111-1111-1111-111111111111","subscriber_id":"aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa","organization_id":"org-a"}],"admin":[{"token":"a"}]}`
	cfg, err := internalauth.Parse(raw, "", "")
	require.NoError(t, err)
	caller, ok := cfg.Authenticate("t")
	require.True(t, ok)
	assert.Equal(t, "11111111-1111-1111-1111-111111111111", caller.Scope.InstallationID)
	admin, ok := cfg.Authenticate("a")
	require.True(t, ok)
	assert.True(t, admin.Scope.Admin)
}
