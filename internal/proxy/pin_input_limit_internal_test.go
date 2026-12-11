package proxy

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/candidates"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/translate"
)

func TestAutomaticPinInputLimit(t *testing.T) {
	const capTokens = 272_000
	pin := sessionpin.Pin{Model: "gpt-5-mini", Provider: providers.ProviderOpenAI}
	env, err := translate.ParseAnthropic([]byte(`{"model":"weave-auto","messages":[{"role":"user","content":"hello"}]}`))
	require.NoError(t, err)
	svc := NewService(nil, dispatch.NewClients(nil), nil, nil, false, "", "", nil)
	for _, tc := range []struct {
		name              string
		input, projected  int
		excluded, wantPin bool
	}{
		{"retain at cap", capTokens, capTokens, false, true},
		{"drop above cap", capTokens + 1, capTokens, false, false},
		{"readmit at cap", capTokens, capTokens, true, true},
		{"keep excluded above calibrated cap", capTokens, capTokens + 1, true, false},
		{"drop above calibrated cap without prior exclusion", capTokens, capTokens + 1, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := router.Request{EstimatedInputTokens: tc.input}
			if tc.excluded {
				req.Candidates.ExcludedModels = map[string]struct{}{pin.Model: {}}
			}
			route := routingpolicy.TurnRoute{ContextEstimate: tc.projected}
			route.TokenizerCalibration = route.TokenizerCalibration.Observe(sessionpin.TokenizerFamilyOpenAI, capTokens, capTokens, time.Now())
			tp := turnPin{pin: pin, found: true}
			screenPinContextWindow(t.Context(), svc, env, translate.RoutingFeatures{}, &route, &req, &tp)
			require.Equal(t, tc.wantPin, tp.found)
			require.Equal(t, tc.wantPin, candidates.AutomaticPinEligible(pin, req))
		})
	}
}

func TestAutomaticContinuationPinInputLimit(t *testing.T) {
	pin := sessionpin.Pin{Model: "gpt-5-mini", Provider: providers.ProviderOpenAI}
	require.True(t, candidates.AutomaticPinEligible(pin, router.Request{EstimatedInputTokens: 272_000}))
	require.False(t, candidates.AutomaticPinEligible(pin, router.Request{EstimatedInputTokens: 272_001}))
}
