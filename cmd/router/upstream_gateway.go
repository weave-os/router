package main

import (
	"log/slog"
	"net/http"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/config"
	"weave-os/router/internal/oidcjwks"
	"weave-os/router/internal/providers/httputil"
)

const upstreamGatewayKeyFetchTimeout = 10 * time.Second

func newUpstreamGatewayJWKSClient() *http.Client {
	return &http.Client{
		Transport: httputil.NewTransportWithResponseHeaderTimeout(
			upstreamGatewayKeyFetchTimeout, upstreamGatewayKeyFetchTimeout, upstreamGatewayKeyFetchTimeout),
		Timeout: upstreamGatewayKeyFetchTimeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func upstreamGatewayIssuers(logger *slog.Logger) ([]auth.UpstreamGatewayIssuer, auth.OIDCKeySet) {
	issuers, err := auth.ParseUpstreamGatewayIssuers(config.GetOr("ROUTER_UPSTREAM_GATEWAY_ISSUERS", ""))
	if err != nil {
		logger.Error("Refusing to boot with invalid upstream gateway issuer configuration", "err", err)
		panic(err)
	}
	if len(issuers) == 0 {
		return nil, nil
	}
	discovery := 0
	for _, issuer := range issuers {
		if issuer.UsesOIDCDiscovery() {
			discovery++
		}
	}
	logger.Info("Upstream gateway service authentication enabled", "issuers", len(issuers), "oidc_issuers", discovery, "static_key_issuers", len(issuers)-discovery)
	if discovery == 0 {
		return issuers, nil
	}
	return issuers, oidcjwks.New(newUpstreamGatewayJWKSClient(), time.Now)
}
