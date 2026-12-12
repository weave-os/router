package server_test

import (
	"encoding/json"
	"testing"

	"weave-os/router/internal/internalauth"

	"github.com/stretchr/testify/require"
)

const testInternalInstallationID = "11111111-1111-1111-1111-111111111111"

func testInternalAuthConfig(t *testing.T, token string) internalauth.Config {
	t.Helper()
	cfg, err := internalauth.Parse("", "", token, testInternalInstallationID)
	require.NoError(t, err)
	return cfg
}

func testInternalAdminAuthConfig(t *testing.T, token string) internalauth.Config {
	t.Helper()
	encoded, err := json.Marshal(token)
	require.NoError(t, err)
	cfg, err := internalauth.Parse(`{"admin":[{"name":"test-admin","token":`+string(encoded)+`}]}`, "", "", "")
	require.NoError(t, err)
	return cfg
}
