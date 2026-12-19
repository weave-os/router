package config_test

import (
	"testing"

	"weave-os/router/internal/config"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPostgresDSNKeepsHostAndPortExact(t *testing.T) {
	for _, tc := range []struct {
		name     string
		host     string
		port     string
		wantHost string
		wantPort uint16
	}{
		{name: "hostname", host: "db.example.test", port: "6432", wantHost: "db.example.test", wantPort: 6432},
		{name: "IPv4", host: "127.0.0.1", port: "6432", wantHost: "127.0.0.1", wantPort: 6432},
		{name: "IPv6 loopback", host: "::1", port: "6432", wantHost: "::1", wantPort: 6432},
		{name: "IPv6 default port", host: "::1", wantHost: "::1", wantPort: 5432},
		{name: "IPv6 compressed", host: "2001:db8::1", port: "6432", wantHost: "2001:db8::1", wantPort: 6432},
		{name: "IPv6 full", host: "2001:db8:0:1:2:3:4:5", port: "6432", wantHost: "2001:db8:0:1:2:3:4:5", wantPort: 6432},
		{name: "IPv6 bracketed", host: "[::1]", port: "6432", wantHost: "::1", wantPort: 6432},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DATABASE_URL", "")
			t.Setenv("POSTGRES_CONNECTION_NAME", "")
			t.Setenv("POSTGRES_USER", "router")
			t.Setenv("POSTGRES_PASSWORD", "synthetic-test-value")
			t.Setenv("POSTGRES_DB", "router")
			t.Setenv("POSTGRES_SSLMODE", "disable")
			t.Setenv("POSTGRES_HOST", tc.host)
			t.Setenv("POSTGRES_PORT", tc.port)
			t.Setenv("PGPORT", "")

			parsed, err := pgxpool.ParseConfig(config.PostgresDSN())
			require.NoError(t, err)
			assert.Equal(t, tc.wantHost, parsed.ConnConfig.Host)
			assert.Equal(t, tc.wantPort, parsed.ConnConfig.Port)
		})
	}
}
