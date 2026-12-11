package proxy

import (
	"context"
	"net/http"
	"testing"

	"weave-os/router/internal/providers"

	"github.com/stretchr/testify/assert"
)

func TestHeaderCarriedPlanLoginSurvivesHeaderlessRouting(t *testing.T) {
	svc := newServiceWithProviders(t, map[string]providers.Client{providers.ProviderAnthropic: &captureTestProvider{}})
	login := http.Header{"Authorization": {"Bearer sk-ant-oat01-synthetic"}}

	assert.Empty(t, planProvidersForRequest(context.Background(), svc, nil))
	assert.Contains(t, planProvidersForRequest(svc.withSubscriptionFundingAuthorization(context.Background(), login), svc, nil), providers.ProviderAnthropic, "fallback, rescue and usage paths keep the entry request's plan login")
}
