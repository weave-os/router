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

	require.NoError(t, internalauth.AuthorizeInstallation(ctx, tenant.Scope.InstallationID))
	require.ErrorIs(t, internalauth.AuthorizeInstallation(ctx, "22222222-2222-2222-2222-222222222222"), internalauth.ErrTenantScopeRejected)
	require.ErrorIs(t, internalauth.AuthorizeInstallation(ctx, ""), internalauth.ErrTenantScopeRejected)
	require.ErrorIs(t, internalauth.AuthorizeSubscriber(ctx, "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"), internalauth.ErrTenantScopeRejected)
	require.ErrorIs(t, internalauth.AuthorizeOrganization(ctx, "org-b"), internalauth.ErrTenantScopeRejected)
	require.NoError(t, internalauth.AuthorizeInstallation(adminCtx, "22222222-2222-2222-2222-222222222222"))
	require.NoError(t, internalauth.AuthorizeSubscriber(adminCtx, "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"))

	trustedInProcess := context.Background()
	require.NoError(t, internalauth.AuthorizeInstallation(trustedInProcess, "22222222-2222-2222-2222-222222222222"))
}

func TestParseRejectsInvalidConfiguration(t *testing.T) {
	for name, raw := range map[string]string{
		"unknown field":     `{"unknown":true}`,
		"null document":     `null`,
		"array document":    `[]`,
		"scalar document":   `123`,
		"duplicate token":   `{"scoped":[{"token":"t","installation_id":"11111111-1111-1111-1111-111111111111"},{"token":"t","subscriber_id":"aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"}]}`,
		"empty token":       `{"scoped":[{"token":"","installation_id":"11111111-1111-1111-1111-111111111111"}]}`,
		"no tenant binding": `{"scoped":[{"token":"t"}]}`,
		"malformed uuid":    `{"scoped":[{"token":"t","installation_id":"not-a-uuid"}]}`,
		"admin with tenant": `{"admin":[{"token":"t","installation_id":"11111111-1111-1111-1111-111111111111"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := internalauth.Parse(raw, "", "", "")
			require.Error(t, err)
		})
	}
}

func TestParseAcceptsScopedAndAdminCallers(t *testing.T) {
	raw := `{"scoped":[{"token":"t","installation_id":"11111111-1111-1111-1111-111111111111","subscriber_id":"aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa","organization_id":"org-a"}],"admin":[{"token":"a"}]}`
	cfg, err := internalauth.Parse(raw, "", "", "")
	require.NoError(t, err)
	caller, ok := cfg.Authenticate("t")
	require.True(t, ok)
	assert.Equal(t, "11111111-1111-1111-1111-111111111111", caller.Scope.InstallationID)
	admin, ok := cfg.Authenticate("a")
	require.True(t, ok)
	assert.True(t, admin.Scope.Admin)
}

func TestParseRejectsTrailingJSONDocument(t *testing.T) {
	raw := `{"admin":[{"token":"t"}]}{"admin":[{"token":"evil"}]}`
	_, err := internalauth.Parse(raw, "", "", "")
	require.Error(t, err)
}

func TestParseAcceptsExplicitAdminTokenEnv(t *testing.T) {
	cfg, err := internalauth.Parse("", "admin-token", "", "")
	require.NoError(t, err)
	caller, ok := cfg.Authenticate("admin-token")
	require.True(t, ok)
	assert.True(t, caller.Scope.Admin)
}

func TestScopeCanonicalizesRequestUUIDs(t *testing.T) {
	scope := internalauth.Scope{InstallationID: "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", SubscriberID: "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"}
	assert.True(t, scope.AllowsInstallation("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"))
	assert.True(t, scope.AllowsInstallation("AAAAAAAA-AAAA-AAAA-AAAA-AAAAAAAAAAAA"))
	assert.True(t, scope.AllowsSubscriber("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"))
	assert.False(t, scope.AllowsInstallation("22222222-2222-2222-2222-222222222222"))
}
