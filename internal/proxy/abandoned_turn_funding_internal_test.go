package proxy

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/subscriptions"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	abandonedFundingStreamStart = "event: message_start\n" +
		`data: {"type":"message_start","message":{"id":"msg_1","role":"assistant","model":"claude-opus-4-8","content":[],"usage":{"input_tokens":1200,"output_tokens":1,"cache_read_input_tokens":90000}}}` +
		"\n\n" +
		"event: content_block_start\n" +
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}` +
		"\n\n" +
		"event: content_block_delta\n" +
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial answer"}}` +
		"\n\n"
	abandonedFundingStreamEnd = "event: content_block_stop\n" +
		`data: {"type":"content_block_stop","index":0}` +
		"\n\n" +
		"event: message_delta\n" +
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":40}}` +
		"\n\n" +
		"event: message_stop\n" +
		`data: {"type":"message_stop"}` +
		"\n\n"
)

// abandonedFundingProvider streams one Anthropic turn on whatever credential
// dispatch resolved. failPlan fails attempts on a subscription token before any
// byte; clientLeaves ends the request once the upstream reported usage, or
// before it streamed anything when silent is set, and leaveErr is what the
// attempt then returns (a client disconnect by default).
type abandonedFundingProvider struct {
	failPlan     bool
	silent       bool
	clientLeaves func()
	leaveErr     error
	served       []*requestcontext.Credentials
}

func (*abandonedFundingProvider) SupportsSubscriptions() bool { return true }

func (p *abandonedFundingProvider) Proxy(ctx context.Context, _ router.Decision, _ providers.PreparedRequest, w http.ResponseWriter, _ *http.Request) error {
	creds := credentials.CredentialsFromContext(ctx)
	p.served = append(p.served, creds)
	if p.failPlan && creds != nil && creds.OAuth {
		return upstreamErr(http.StatusServiceUnavailable, `{"error":{"type":"overloaded_error"}}`)
	}
	if !p.silent {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, abandonedFundingStreamStart)
	}
	if p.clientLeaves != nil {
		p.clientLeaves()
		if p.leaveErr != nil {
			return p.leaveErr
		}
		return context.Canceled
	}
	_, _ = io.WriteString(w, abandonedFundingStreamEnd)
	return nil
}

func (*abandonedFundingProvider) Passthrough(context.Context, providers.PreparedRequest, http.ResponseWriter, *http.Request) error {
	return providers.ErrNotImplemented
}

// A turn on an installation's linked Claude seat is paid by that subscription.
// Interrupting it after the upstream reported usage still records the usage,
// but must not move the charge onto Weave credits.
func TestAbandonedTurnOnLinkedSeatIsNotChargedToCredits(t *testing.T) {
	surfaces := []struct {
		name string
		path string
		body string
		call func(*Service, context.Context, []byte, http.ResponseWriter, *http.Request) error
	}{
		{name: "messages", path: "/v1/messages", call: (*Service).ProxyMessages,
			body: `{"model":"auto","max_tokens":1024,"stream":true,"messages":[{"role":"user","content":"inspect synthetic input"}]}`},
		{name: "chat completions", path: "/v1/chat/completions", call: (*Service).ProxyOpenAIChatCompletion,
			body: `{"model":"auto","stream":true,"messages":[{"role":"user","content":"inspect synthetic input"}]}`},
		{name: "responses", path: "/v1/responses", call: (*Service).ProxyOpenAIResponses,
			body: `{"model":"auto","stream":true,"input":[{"role":"user","content":"inspect synthetic input"}]}`},
	}
	for _, surface := range surfaces {
		for _, abandoned := range []bool{false, true} {
			t.Run(surface.name+"/"+abandonedFundingCase(abandoned), func(t *testing.T) {
				ctx, cancel := context.WithCancel(managedSubscriptionTestContext())
				defer cancel()
				ctx = context.WithValue(ctx, requestcontext.ExternalIDContextKey{}, "org-synthetic")
				ctx = context.WithValue(ctx, requestcontext.InstallationIDContextKey{}, "11111111-1111-1111-1111-111111111111")
				upstream := &abandonedFundingProvider{}
				if abandoned {
					upstream.clientLeaves = cancel
				}
				repo := &auxBillingRepo{}
				model := catalog.ModelIDClaudeOpus48.String()
				svc := withHMMPorts(NewService(
					staticRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: model}},
					dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: upstream}),
					nil, nil, false, providers.ProviderAnthropic, model, nil)).
					WithManagedSubscriptions(&scriptedSubscriptionLeaser{leases: []subscriptions.Lease{{AccountID: "synthetic-seat", AccessToken: "sk-ant-oat01-synthetic-linked-seat"}}}).
					WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderAnthropic: {}})
				svc.billing = billing.NewService(repo)
				svc.engine.SetRetrySleep(noopSleep)
				request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, surface.path, strings.NewReader(surface.body))

				_ = surface.call(svc, ctx, []byte(surface.body), httptest.NewRecorder(), request)

				require.Len(t, upstream.served, 1)
				require.NotNil(t, upstream.served[0])
				require.True(t, upstream.served[0].OAuth, "the attempt ran on the linked seat's token")
				debits := repo.snapshot()
				require.Len(t, debits, 1, "the turn is accounted exactly once")
				assert.Positive(t, debits[0].NotionalCostMicros, "the usage is still recorded")
				assert.Zero(t, debits[0].DeltaUsdMicros, "the subscription paid for this turn, not Weave credits")
			})
		}
	}
}

// The mirror case: the caller's plan failed before any byte and the Weave key
// served the turn. That key paid for the tokens, so the organization owes them
// whether the stream completed or the client left.
func TestAbandonedPaidRescueOfPlanTurnIsStillCharged(t *testing.T) {
	in := parityAnthropicIngress()
	for _, abandoned := range []bool{false, true} {
		t.Run(abandonedFundingCase(abandoned), func(t *testing.T) {
			ctx, cancel := context.WithCancel(in.subCtx())
			defer cancel()
			ctx = context.WithValue(ctx, requestcontext.ExternalIDContextKey{}, "org-synthetic")
			upstream := &abandonedFundingProvider{failPlan: true}
			if abandoned {
				upstream.clientLeaves = cancel
			}
			repo := &auxBillingRepo{}
			svc := in.parityService(upstream)
			svc.billing = billing.NewService(repo)
			rec, req, body := in.request(t, true)

			_ = in.call(svc, ctx, body, rec, req)

			require.GreaterOrEqual(t, len(upstream.served), 2)
			require.True(t, upstream.served[0] != nil && upstream.served[0].OAuth, "the plan is tried first")
			last := upstream.served[len(upstream.served)-1]
			require.False(t, last != nil && last.OAuth, "the attempt that streamed ran on the paid key")
			debits := repo.snapshot()
			require.Len(t, debits, 1, "the turn is accounted exactly once")
			assert.Negative(t, debits[0].DeltaUsdMicros, "tokens served on the Weave key are charged to the organization")
		})
	}
}

// Only a turn the seat streamed usage for, and the client then walked away
// from, is accounted. A turn the stall watchdog cut, or one the client left
// before the seat streamed anything, has no serving credential and no debit.
func TestTurnTheSeatDidNotServeIsNotAttributedToIt(t *testing.T) {
	for _, tc := range []struct {
		name     string
		upstream func(cancel context.CancelCauseFunc) *abandonedFundingProvider
	}{
		{name: "cut by the stall watchdog after usage", upstream: func(cancel context.CancelCauseFunc) *abandonedFundingProvider {
			return &abandonedFundingProvider{clientLeaves: func() { cancel(providers.ErrUpstreamOutputStall) }, leaveErr: providers.ErrUpstreamOutputStall}
		}},
		{name: "client leaves before the seat streams", upstream: func(cancel context.CancelCauseFunc) *abandonedFundingProvider {
			return &abandonedFundingProvider{silent: true, clientLeaves: func() { cancel(nil) }}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(managedSubscriptionTestContext())
			defer cancel(nil)
			ctx = context.WithValue(ctx, requestcontext.ExternalIDContextKey{}, "org-synthetic")
			ctx = context.WithValue(ctx, requestcontext.InstallationIDContextKey{}, "11111111-1111-1111-1111-111111111111")
			upstream := tc.upstream(cancel)
			repo := &auxBillingRepo{}
			model := catalog.ModelIDClaudeOpus48.String()
			svc := withHMMPorts(NewService(
				staticRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: model}},
				dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: upstream}),
				nil, nil, false, providers.ProviderAnthropic, model, nil)).
				WithManagedSubscriptions(&scriptedSubscriptionLeaser{leases: []subscriptions.Lease{{AccountID: "synthetic-seat", AccessToken: "sk-ant-oat01-synthetic-linked-seat"}}}).
				WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderAnthropic: {}})
			svc.billing = billing.NewService(repo)
			svc.engine.SetRetrySleep(noopSleep)
			body := `{"model":"auto","max_tokens":1024,"stream":true,"messages":[{"role":"user","content":"inspect synthetic input"}]}`
			request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(body))

			_ = svc.ProxyMessages(ctx, []byte(body), httptest.NewRecorder(), request)

			require.Len(t, upstream.served, 1)
			usage := managedSubscriptionUsageOf(ctx)
			assert.False(t, usage.Finished, "the turn has no serving credential")
			assert.False(t, usage.Served, "the seat is not marked as having served it")
			assert.Empty(t, repo.snapshot())
		})
	}
}

func abandonedFundingCase(abandoned bool) string {
	if abandoned {
		return "client interrupts after usage"
	}
	return "completed stream"
}
