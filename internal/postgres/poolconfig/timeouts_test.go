package poolconfig

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

func TestConfigureTimeoutsReplacesLongerConnectionDefaults(t *testing.T) {
	config, err := pgxpool.ParseConfig("postgres://router:router@localhost/router?sslmode=disable")
	require.NoError(t, err)
	config.ConnConfig.RuntimeParams["lock_timeout"] = "10min"
	config.ConnConfig.RuntimeParams["statement_timeout"] = "10min"

	ConfigureTimeouts(config)

	require.Equal(t, lockTimeout, config.ConnConfig.RuntimeParams["lock_timeout"])
	require.Equal(t, statementTimeout, config.ConnConfig.RuntimeParams["statement_timeout"])
}

func TestConfigureTimeoutsPinsSessionTimeZoneToUTC(t *testing.T) {
	for _, dsn := range []string{
		"postgres://router:router@localhost/router?sslmode=disable",
		"postgres://router:router@localhost/router?sslmode=disable&timezone=America/Los_Angeles",
		"postgres://router:router@localhost/router?sslmode=disable&TimeZone=America/Los_Angeles",
		"host=localhost user=router password=router dbname=router sslmode=disable TimeZone=America/Los_Angeles",
		"host=localhost user=router password=router dbname=router sslmode=disable TIMEZONE=America/Los_Angeles timezone=Asia/Kolkata",
	} {
		config, err := pgxpool.ParseConfig(dsn)
		require.NoError(t, err)

		ConfigureTimeouts(config)

		timeZones := map[string]string{}
		for key, value := range config.ConnConfig.RuntimeParams {
			if strings.EqualFold(key, "timezone") {
				timeZones[key] = value
			}
		}
		require.Equal(t, map[string]string{"timezone": "UTC"}, timeZones, dsn)
	}
}
