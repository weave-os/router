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
	jwksClient := &http.Client{
		Transport: httputil.NewPublicOnlyTransport(10*time.Second, 10*time.Second),
		Timeout:   10 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return issuers, oidcjwks.New(jwksClient, time.Now)
}
