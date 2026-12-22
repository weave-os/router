package main

import (
	"weave-os/router/internal/config"
	googleProvider "weave-os/router/internal/providers/google"
)

func antigravityCloudCodeUpstream() *googleProvider.CloudCodeUpstream {
	upstream, err := googleProvider.NewCloudCodeUpstream(config.GetOr("ANTIGRAVITY_CLOUD_CODE_URL", googleProvider.CloudCodeBaseURL))
	if err != nil {
		panic(err)
	}
	return upstream
}
