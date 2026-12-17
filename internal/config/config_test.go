package config_test

import (
	"net/url"
	"testing"

	"weave-os/router/internal/config"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseModelIDMap(t *testing.T) {
	got, err := config.ParseModelIDMap("")
	require.NoError(t, err)
	assert.Nil(t, got)

	got, err = config.ParseModelIDMap("  ")
	require.NoError(t, err)
	assert.Nil(t, got)

	got, err = config.ParseModelIDMap("deepseek/deepseek-v4-flash=deepseek-v4-flash,deepseek/deepseek-v4-pro=deepseek-v4-pro,moonshotai/kimi-k2.6=kimi-k2.6,xiaomi/mimo-v2.5-pro=mimo-v2.5-pro,z-ai/glm-5.2=glm-5.2")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{
		"deepseek/deepseek-v4-flash": "deepseek-v4-flash",
		"deepseek/deepseek-v4-pro":   "deepseek-v4-pro",
		"moonshotai/kimi-k2.6":       "kimi-k2.6",
		"xiaomi/mimo-v2.5-pro":       "mimo-v2.5-pro",
		"z-ai/glm-5.2":               "glm-5.2",
	}, got)

	_, err = config.ParseModelIDMap("no-equals")
	require.Error(t, err)

	_, err = config.ParseModelIDMap("=bare")
	require.Error(t, err)

	_, err = config.ParseModelIDMap("a=b,a=c")
	require.Error(t, err)
}

func TestTranslationCompatibilityMode(t *testing.T) {
	t.Setenv("ROUTER_TRANSLATION_COMPATIBILITY_MODE", "")
	mode, err := config.TranslationCompatibilityMode()
	require.NoError(t, err)
	assert.Equal(t, "shadow", mode)

	t.Setenv("ROUTER_TRANSLATION_COMPATIBILITY_MODE", "EnFoRcE")
	mode, err = config.TranslationCompatibilityMode()
	require.NoError(t, err)
	assert.Equal(t, "enforce", mode)

	t.Setenv("ROUTER_TRANSLATION_COMPATIBILITY_MODE", "invalid")
	_, err = config.TranslationCompatibilityMode()
	require.Error(t, err)
}

// The DSN userinfo is decoded by net/url (which pgx uses), where "+" stays a
// literal plus; a password escaped for a query string turns every space into
// "+" and the router authenticates with the wrong password.
func TestPostgresDSNKeepsCredentialsExact(t *testing.T) {
	const user, password, db = "svc user", "correct horse+battery:@/?#%", "router db"
	for _, tc := range []struct {
		name string
		env  map[string]string
	}{
		{name: "tcp", env: map[string]string{"POSTGRES_HOST": "db.internal", "POSTGRES_PORT": "6432"}},
		{name: "cloud sql socket", env: map[string]string{"POSTGRES_CONNECTION_NAME": "proj:region:inst"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DATABASE_URL", "")
			t.Setenv("POSTGRES_USER", user)
			t.Setenv("POSTGRES_PASSWORD", password)
			t.Setenv("POSTGRES_DB", db)
			t.Setenv("POSTGRES_CONNECTION_NAME", "")
			for key, value := range tc.env {
				t.Setenv(key, value)
			}

			parsed, err := url.Parse(config.PostgresDSN())
			require.NoError(t, err)
			gotPassword, ok := parsed.User.Password()
			require.True(t, ok)
			assert.Equal(t, user, parsed.User.Username())
			assert.Equal(t, password, gotPassword)
			assert.Equal(t, "/"+db, parsed.Path)
		})
	}
}
