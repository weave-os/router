package admin_test

import (
	"testing"

	"weave-os/router/internal/internalauth"

	"github.com/stretchr/testify/require"
)

const testInternalInstallationID = "11111111-1111-1111-1111-111111111111"

func testInternalAuthConfig(t *testing.T, token string) internalauth.Config {
	t.Helper()
	cfg, err := internalauth.Parse(`{"scoped":[{"name":"test-tenant","token":"`+token+`","installation_id":"`+testInternalInstallationID+`","subscriber_id":"`+testSubscriberID+`"}]}`, "", "")
	require.NoError(t, err)
	return cfg
}
