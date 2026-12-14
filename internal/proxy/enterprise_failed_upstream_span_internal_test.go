package proxy

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/observability/otel"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/telemetry"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonv1 "go.opentelemetry.io/proto/otlp/common/v1"
	"google.golang.org/protobuf/proto"
)

// A Claude Enterprise seat whose upstream call never answers is still billed to
// that seat, so its router.upstream span must carry the plan verified for the
// request even though no attempt finished.
func TestFailedUpstreamOnEnterpriseSeatMarksTheUpstreamSpan(t *testing.T) {
	for _, plan := range []providers.SubscriptionPlan{providers.SubscriptionPlanEnterprise, providers.SubscriptionPlanMax} {
		t.Run(string(plan), func(t *testing.T) {
			attributes := failedSubscriptionUpstreamSpan(t, plan)
			assert.Equal(t, requestcontext.SourceSubscription, attributes["credential.source"].GetStringValue())
			if plan != providers.SubscriptionPlanEnterprise {
				require.NotContains(t, attributes, "subscription.claude_enterprise")
				return
			}
			require.Contains(t, attributes, "subscription.claude_enterprise", "a failed call on an Enterprise seat keeps the seat's verified plan")
			assert.True(t, attributes["subscription.claude_enterprise"].GetBoolValue())
		})
	}
}

// failedSubscriptionUpstreamSpan serves one turn on the caller's own Claude
// login of the given plan, where every upstream call times out awaiting
// response headers, and returns the exported router.upstream span attributes.
func failedSubscriptionUpstreamSpan(t *testing.T, plan providers.SubscriptionPlan) map[string]*commonv1.AnyValue {
	t.Helper()
	var mu sync.Mutex
	var upstreamSpans []map[string]*commonv1.AnyValue
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var exported coltracepb.ExportTraceServiceRequest
		assert.NoError(t, proto.Unmarshal(body, &exported))
		mu.Lock()
		defer mu.Unlock()
		for _, resource := range exported.ResourceSpans {
			for _, scope := range resource.ScopeSpans {
				for _, span := range scope.Spans {
					if span.Name != "router.upstream" {
						continue
					}
					attributes := make(map[string]*commonv1.AnyValue, len(span.Attributes))
					for _, attribute := range span.Attributes {
						attributes[attribute.Key] = attribute.Value
					}
					upstreamSpans = append(upstreamSpans, attributes)
				}
			}
		}
	}))
	defer collector.Close()
	emitter, err := otel.NewEmitter(otel.EmitterConfig{Endpoint: collector.URL, Workers: 1, QueueSize: 100, BatchSize: 1, FlushInterval: time.Millisecond})
	require.NoError(t, err)

	headerTimeout := &url.Error{Op: "Post", URL: "https://api.anthropic.com/v1/messages", Err: errors.New("http2: timeout awaiting response headers")}
	ingress := parityAnthropicIngress()
	upstream := &parityUpstream{subErr: headerTimeout, paidErr: headerTimeout}
	svc := withHMMPorts(NewService(
		staticRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: ingress.model, Reason: "test"}},
		dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: upstream}),
		emitter, nil, false, providers.ProviderAnthropic, ingress.model, nil)).
		WithClaudeSubscriptionPlanReader(subscriptionPlanReaderFunc(func(context.Context, []byte) (providers.SubscriptionPlan, error) {
			return plan, nil
		}))
	svc.engine.SetRetrySleep(noopSleep)
	ctx := context.WithValue(context.Background(), credentials.AnthropicSubscriptionContextKey{}, ingress.token)
	ctx = context.WithValue(ctx, requestcontext.InstallationIDContextKey{}, parityInstallationID)
	rec, req, body := ingress.request(t, false)

	proxyErr := ingress.call(svc, ctx, body, rec, req)

	require.Error(t, proxyErr)
	require.Zero(t, upstreamStatus(proxyErr), "the upstream never answered")
	require.Positive(t, upstream.subDispatches, "the turn was attempted on the caller's own login")
	require.NoError(t, emitter.Shutdown(context.Background()))
	mu.Lock()
	defer mu.Unlock()
	require.Len(t, upstreamSpans, 1)
	return upstreamSpans[0]
}

// A failed turn takes the Enterprise mark only from the credential it actually
// attempted: an Enterprise pool seat that failed cannot mark the caller's own
// re-resolved login, and a request-wide plan alone marks nothing.
func TestFailedTurnEnterpriseMarkFollowsTheAttemptedCredential(t *testing.T) {
	enterpriseSeat := &requestcontext.Credentials{APIKey: []byte("synthetic-enterprise-seat"), OAuth: true, Source: requestcontext.SourceSubscription, SubscriptionPlan: providers.SubscriptionPlanEnterprise}
	for _, tc := range []struct {
		name         string
		attempted    *requestcontext.Credentials
		requestToken string
		want         bool
	}{
		{name: "same credential attempted", attempted: enterpriseSeat, requestToken: "synthetic-enterprise-seat", want: true},
		{name: "different credential attempted", attempted: enterpriseSeat, requestToken: "synthetic-caller-login"},
		{name: "nothing attempted", requestToken: "synthetic-enterprise-seat"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := credentials.WithManagedSubscriptionUsage(context.Background())
			usage := mustAs[*credentials.ManagedSubscriptionUsage](t, ctx.Value(credentials.ManagedSubscriptionUsageContextKey{}))
			usage.SubscriptionAttempted = tc.attempted != nil
			usage.ClaudeSubscriptionPlan = providers.SubscriptionPlanEnterprise
			usage.AttemptedClaudeCredentials = tc.attempted
			ctx = context.WithValue(ctx, credentials.ClaudeSubscriptionPlanKey{}, providers.SubscriptionPlanEnterprise)
			ctx = context.WithValue(ctx, requestcontext.CredentialsContextKey{}, &requestcontext.Credentials{APIKey: []byte(tc.requestToken), OAuth: true, Source: requestcontext.SourceSubscription})

			attrs := telemetry.NewAttrBuilder(4)
			(&Service{}).applySubscriptionSpanTelemetry(ctx, attrs, "auto", "claude-sonnet-5")
			marked := false
			for _, attr := range attrs.Build() {
				if attr.Key == "subscription.claude_enterprise" {
					marked = attr.Value.GetBoolValue()
				}
			}
			assert.Equal(t, tc.want, marked)
		})
	}
}
