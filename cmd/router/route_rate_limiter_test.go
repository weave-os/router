package main

import (
	"testing"

	"weave-os/router/internal/server"

	"github.com/stretchr/testify/assert"
)

func TestRouteDefaultRequestsPerMinute(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		mode server.DeploymentMode
		want int
	}{
		{"managed unset", "", server.DeploymentModeManaged, managedRouteDefaultRequestsPerMinute},
		{"self-hosted unset", "", server.DeploymentModeSelfHosted, 0},
		{"explicit", "500", server.DeploymentModeSelfHosted, 500},
		{"disabled", "0", server.DeploymentModeManaged, 0},
		{"invalid", "fast", server.DeploymentModeManaged, managedRouteDefaultRequestsPerMinute},
		{"negative", "-1", server.DeploymentModeSelfHosted, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(routeDefaultRequestsPerMinuteEnv, tc.raw)
			assert.Equal(t, tc.want, routeDefaultRequestsPerMinute(tc.mode))
		})
	}
}
