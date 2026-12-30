package proxy

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"weave-os/router/internal/credentials/usage"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"
	"weave-os/router/internal/sse"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const siblingDeclineNeedle = "parity-plan-rate-limit-detail"

// siblingDeclineCase is one ingress whose routed model has a scored sibling
// on another keyed provider, so the sibling walk is armed by the plan
// credential and every earlier error is held back for it.
type siblingDeclineCase struct {
	in        parityIngress
	sibling   router.Decision
	errorBody string
	errorType string
	// streamPreludeFirst marks an ingress that sends its routing prelude
	// before dispatch on a stream: the status and headers are already on the
	// wire, so the held error can only arrive as an SSE data frame.
	streamPreludeFirst bool
}

func siblingDeclineCases() []siblingDeclineCase {
	return []siblingDeclineCase{
		{
			in:        parityAnthropicIngress(),
			sibling:   router.Decision{Provider: providers.ProviderOpenAI, Model: rescuerModel},
			errorBody: `{"type":"error","error":{"type":"rate_limit_error","message":"` + siblingDeclineNeedle + `"}}`,
			errorType: "rate_limit_error",
		},
		{
			in:                 parityCodexIngress(),
			sibling:            router.Decision{Provider: providers.ProviderAnthropic, Model: overloadRescuerModel},
			errorBody:          `{"error":{"type":"rate_limit_exceeded","message":"` + siblingDeclineNeedle + `"}}`,
			errorType:          "rate_limit_exceeded",
			streamPreludeFirst: true,
		},
	}
}

func (tc siblingDeclineCase) service(upstream, sibling providers.Client) *Service {
	in := tc.in
	decision := router.Decision{Provider: in.provider, Model: in.model, Reason: "test", Metadata: &router.RoutingMetadata{
		CandidateModels:    []string{in.model, tc.sibling.Model},
		CandidateProviders: map[string]string{tc.sibling.Model: tc.sibling.Provider},
	}}
	svc := withHMMPorts(NewService(
		staticRouter{decision: decision},
		dispatch.NewClients(map[string]providers.Client{in.provider: upstream, tc.sibling.Provider: sibling}),
		nil, nil, false, in.provider, in.model, nil)).
		WithDeploymentKeyedProviders(map[string]struct{}{in.provider: {}, tc.sibling.Provider: {}}).
		WithUsageObserver(usage.NewObserver([]byte("sibling-decline-quota-salt"), time.Hour, time.Now))
	svc.engine.SetRetrySleep(noopSleep)
	return svc
}

// sseDataContaining returns the data of the first SSE event in body whose data
// carries needle.
func sseDataContaining(body, needle string) (string, bool) {
	buf := []byte(body)
	for {
		event, n := sse.SplitNext(buf)
		if n == 0 {
			return "", false
		}
		buf = buf[n:]
		if _, data := sse.ParseJSONEvent(event); strings.Contains(string(data), needle) {
			return string(data), true
		}
	}
}

// A spent plan whose same-model retry on the paid key is throttled too leaves
// the sibling walk shut: without a plan 5xx no paid sibling is bought. The
// throttle the walk held back must still reach the client, once, with the
// upstream error type and, where the status is not yet sent, the replayed
// Retry-After.
func TestSubscriptionFailoverParity_HeldErrorDeliveryAfterSiblingDecline(t *testing.T) {
	for _, tc := range siblingDeclineCases() {
		in := tc.in
		throttled := &providers.UpstreamErrorResponse{
			Status:  http.StatusTooManyRequests,
			Headers: http.Header{"Retry-After": []string{"120"}},
			Body:    []byte(tc.errorBody),
		}

		t.Run(in.name+"/buffered response replays the upstream error once", func(t *testing.T) {
			upstream := in.quotaFailureUpstream(throttled, false)
			sibling := &failingClient{err: providers.ErrNotImplemented}
			svc := tc.service(upstream, sibling)
			rec, req, body := in.request(t, false)

			require.Error(t, in.call(svc, in.subCtx(), body, rec, req))
			require.Positive(t, upstream.paidDispatches, "the scenario under test is a throttled same-model retry")
			assert.Zero(t, sibling.calls, "a throttle is not capacity evidence, so no paid sibling is dispatched")
			assert.Equal(t, http.StatusTooManyRequests, rec.Code)
			assert.Equal(t, []string{"120"}, rec.Header().Values("Retry-After"))
			assert.Equal(t, tc.errorType, gjson.Get(rec.Body.String(), "error.type").String())
			assert.Equal(t, 1, countOccurrences(rec.Body.String(), siblingDeclineNeedle),
				"the held upstream error must reach the client exactly once")
		})

		t.Run(in.name+"/stream delivers the upstream error once", func(t *testing.T) {
			upstream := in.quotaFailureUpstream(throttled, true)
			sibling := &failingClient{err: providers.ErrNotImplemented}
			svc := tc.service(upstream, sibling)
			rec, req, body := in.request(t, true)

			require.Error(t, in.call(svc, in.subCtx(), body, rec, req))
			require.Positive(t, upstream.paidDispatches, "the scenario under test is a throttled same-model retry")
			assert.Zero(t, sibling.calls, "a throttle is not capacity evidence, so no paid sibling is dispatched")
			assert.Equal(t, 1, countOccurrences(rec.Body.String(), siblingDeclineNeedle),
				"the held upstream error must reach the client exactly once")
			if !tc.streamPreludeFirst {
				assert.Equal(t, http.StatusTooManyRequests, rec.Code)
				assert.Equal(t, []string{"120"}, rec.Header().Values("Retry-After"))
				assert.Equal(t, tc.errorType, gjson.Get(rec.Body.String(), "error.type").String())
				return
			}
			require.Contains(t, rec.Body.String(), "✦ **Weave Router**",
				"the scenario under test needs the routing prelude already on the wire")
			data, ok := sseDataContaining(rec.Body.String(), siblingDeclineNeedle)
			require.True(t, ok, "the held upstream error must arrive as a complete SSE frame, got %q", rec.Body.String())
			assert.Equal(t, tc.errorType, gjson.Get(data, "error.type").String())
		})
	}
}
