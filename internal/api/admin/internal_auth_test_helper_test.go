package admin_test

import (
	"encoding/json"
	"testing"

	"weave-os/router/internal/internalauth"

	"github.com/stretchr/testify/require"
)

const testInternalInstallationID = "11111111-1111-1111-1111-111111111111"

func testInternalAuthConfig(t *testing.T, token string) internalauth.Config {
	t.Helper()
	return testInternalScopeConfig(t, token, testInternalInstallationID)
}

func testInternalScopeConfig(t *testing.T, token, installationID string) internalauth.Config {
	t.Helper()
	encodedToken, err := json.Marshal(token)
	require.NoError(t, err)
	raw := `{"scoped":[{"name":"test-tenant","token":` + string(encodedToken) + `,"installation_id":"` + installationID + `","subscriber_id":"` + testSubscriberID + `"}]}`
	cfg, err := internalauth.Parse(raw, "", "", "")
	require.NoError(t, err)
	return cfg
}
