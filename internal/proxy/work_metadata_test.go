package proxy_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	"google.golang.org/protobuf/proto"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/observability/otel"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/anthropic"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/telemetry/capture"
)

var workMetadataHeaders = []string{"X-Weave-Work-Item-Id", "X-Weave-Agent-Name", "X-Weave-Agent-Id", "X-Weave-Parent-Agent-Id"}

var workMetadataAttributes = []string{"work.item.id", "gen_ai.agent.name", "gen_ai.agent.id", "work.agent.parent.id"}

type workMetadataTurn struct {
	callLogAttrs     map[string]string
	upstreamHeaders  http.Header
	proxyErr         error
	responseRecorder *httptest.ResponseRecorder
}

type callLogCollector struct {
	mu      sync.Mutex
	attrs   map[string]string
	records int
}

func startCallLogCollector(t *testing.T) (*callLogCollector, *otel.Emitter) {
	t.Helper()
	collector := &callLogCollector{attrs: map[string]string{}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.HasSuffix(r.URL.Path, "/v1/logs") {
			var exported collogspb.ExportLogsServiceRequest
			assert.NoError(t, proto.Unmarshal(body, &exported))
			collector.mu.Lock()
			for _, resource := range exported.ResourceLogs {
				for _, scope := range resource.ScopeLogs {
					for _, record := range scope.LogRecords {
						collector.records++
						for _, attribute := range record.Attributes {
							collector.attrs[attribute.Key] = attribute.Value.GetStringValue()
						}
					}
				}
			}
			collector.mu.Unlock()
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)
	emitter, err := otel.NewEmitter(otel.EmitterConfig{Endpoint: server.URL, ServiceName: "test", Workers: 1, QueueSize: 100, BatchSize: 1, FlushInterval: time.Millisecond})
	require.NoError(t, err)
	return collector, emitter
}

func serveWorkMetadataTurn(t *testing.T, ctx context.Context, inbound map[string]string) workMetadataTurn {
	t.Helper()
	collector, emitter := startCallLogCollector(t)

	var upstreamHeaders http.Header
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHeaders = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","role":"assistant","content":[{"type":"text","text":"hi"}],"model":"claude-haiku-4-5","stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":2}}`))
	}))
	defer upstream.Close()

	svc := proxy.WithDeps(proxy.WithStrategyPorts(proxy.NewService(
		&fakeRouter{decision: router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-haiku-4-5", Reason: "test"}},
		dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: anthropic.NewClient("test-anthropic-key", upstream.URL)}),
		emitter, nil, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil), hmm.ServingPorts()),
		proxy.Deps{Telemetry: proxy.TelemetryDeps{Clock: time.Now, ContentCapture: capture.Hashed}}).
		WithDeploymentKeyedProviders(map[string]struct{}{providers.ProviderAnthropic: {}}).
		WithRetrySleep(noRetrySleep)

	body := `{"model":"claude-haiku-4-5","max_tokens":64,"messages":[{"role":"user","content":"hello"}]}`
	request := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", strings.NewReader(body))
	for name, value := range inbound {
		request.Header.Set(name, value)
	}
	ctx = context.WithValue(ctx, requestcontext.InstallationIDContextKey{}, "11111111-1111-1111-1111-111111111111")
	recorder := httptest.NewRecorder()

	proxyErr := svc.ProxyMessages(ctx, []byte(body), recorder, request)

	require.NoError(t, emitter.Shutdown(ctx))
	collector.mu.Lock()
	defer collector.mu.Unlock()
	require.Equal(t, 1, collector.records, "one router.call log per upstream call")
	return workMetadataTurn{callLogAttrs: collector.attrs, upstreamHeaders: upstreamHeaders, proxyErr: proxyErr, responseRecorder: recorder}
}

func TestRouterCallCarriesCallerWorkMetadataOnEverySurface(t *testing.T) {
	for _, surface := range []struct {
		ingress  string
		wire     string
		provider string
		model    string
	}{
		{"chat", "chat", providers.ProviderOpenRouter, capChatModel},
		{"responses", "responses", providers.ProviderOpenAI, capResponsesModel},
		{"gemini", "gemini", providers.ProviderGoogle, capGeminiModel},
	} {
		t.Run(surface.ingress, func(t *testing.T) {
			collector, emitter := startCallLogCollector(t)
			provider := &fakeProvider{proxyResponse: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(capWireResponse(surface.wire, false, false)))
			}}
			svc := proxy.WithDeps(proxy.WithStrategyPorts(proxy.NewService(
				&fakeRouter{decision: router.Decision{Provider: surface.provider, Model: surface.model, Reason: "fresh"}},
				dispatch.NewClients(map[string]providers.Client{surface.provider: provider}),
				emitter, nil, false, surface.provider, surface.model, nil), hmm.ServingPorts()),
				proxy.Deps{Telemetry: proxy.TelemetryDeps{Clock: time.Now, ContentCapture: capture.Hashed}}).
				WithIngress(responsesBroadFormats(surface.wire == "responses"))
			ctx := authedCtx("11111111-1111-1111-1111-111111111111")
			newRequest := func(path string) *http.Request {
				request := httptest.NewRequestWithContext(ctx, http.MethodPost, path, nil)
				for index, name := range workMetadataHeaders {
					request.Header.Set(name, "value-"+workMetadataAttributes[index])
				}
				return request
			}

			var proxyErr error
			switch surface.ingress {
			case "chat":
				body := []byte(fmt.Sprintf(`{"model":%q,"max_tokens":64,"messages":[{"role":"user","content":"hello"}]}`, surface.model))
				proxyErr = svc.ProxyOpenAIChatCompletion(ctx, body, httptest.NewRecorder(), newRequest("/v1/chat/completions"))
			case "responses":
				proxyErr = svc.ProxyOpenAIResponses(ctx, []byte(`{"model":"auto","input":"hello"}`), httptest.NewRecorder(), newRequest("/v1/responses"))
			case "gemini":
				proxyErr = svc.ProxyGeminiGenerateContent(ctx, []byte(`{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`), httptest.NewRecorder(), newRequest("/v1beta/models/"+surface.model+":generateContent"))
			}

			require.NoError(t, proxyErr)
			require.NoError(t, emitter.Shutdown(ctx))
			collector.mu.Lock()
			defer collector.mu.Unlock()
			require.Equal(t, 1, collector.records, "one router.call log per upstream call")
			for _, attribute := range workMetadataAttributes {
				assert.Equal(t, "value-"+attribute, collector.attrs[attribute])
			}
		})
	}
}

func TestRouterCallCarriesCallerWorkMetadata(t *testing.T) {
	turn := serveWorkMetadataTurn(t, context.Background(), map[string]string{
		"X-Weave-Work-Item-Id":    "item-812",
		"X-Weave-Agent-Name":      "agent-a",
		"X-Weave-Agent-Id":        "ag-1",
		"X-Weave-Parent-Agent-Id": "ag-0",
	})

	require.NoError(t, turn.proxyErr)
	assert.Equal(t, "item-812", turn.callLogAttrs["work.item.id"])
	assert.Equal(t, "agent-a", turn.callLogAttrs["gen_ai.agent.name"])
	assert.Equal(t, "ag-1", turn.callLogAttrs["gen_ai.agent.id"])
	assert.Equal(t, "ag-0", turn.callLogAttrs["work.agent.parent.id"])
}

func TestRouterCallOmitsWorkMetadataTheCallerDidNotSend(t *testing.T) {
	turn := serveWorkMetadataTurn(t, context.Background(), map[string]string{"X-Weave-Agent-Name": "agent-b"})

	require.NoError(t, turn.proxyErr)
	assert.Equal(t, "agent-b", turn.callLogAttrs["gen_ai.agent.name"])
	for _, attribute := range []string{"work.item.id", "gen_ai.agent.id", "work.agent.parent.id"} {
		assert.NotContains(t, turn.callLogAttrs, attribute)
	}
}

func TestWorkMetadataHeadersAreNotForwardedUpstream(t *testing.T) {
	inbound := map[string]string{}
	for _, name := range workMetadataHeaders {
		inbound[name] = "synthetic-value"
	}

	turn := serveWorkMetadataTurn(t, context.Background(), inbound)

	require.NoError(t, turn.proxyErr)
	require.NotNil(t, turn.upstreamHeaders, "the turn must reach the upstream provider")
	for _, name := range workMetadataHeaders {
		assert.Empty(t, turn.upstreamHeaders.Values(name), "%s must not reach the provider", name)
	}
}

func TestInvalidWorkMetadataIsDroppedWithoutFailingTheTurn(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value string
	}{
		{name: "oversized", value: strings.Repeat("a", 129)},
		{name: "space", value: "work item"},
		{name: "control character", value: "item\x01812"},
		{name: "quote", value: `item"812`},
		{name: "non ASCII", value: "itém-812"},
		{name: "blank", value: "   "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inbound := map[string]string{}
			for _, name := range workMetadataHeaders {
				inbound[name] = tc.value
			}

			turn := serveWorkMetadataTurn(t, context.Background(), inbound)

			require.NoError(t, turn.proxyErr)
			assert.Equal(t, http.StatusOK, turn.responseRecorder.Code)
			for _, attribute := range workMetadataAttributes {
				assert.NotContains(t, turn.callLogAttrs, attribute)
			}
		})
	}
}

func TestWorkMetadataValueAtTheLengthLimitIsKept(t *testing.T) {
	atLimit := strings.Repeat("a", 128)

	turn := serveWorkMetadataTurn(t, context.Background(), map[string]string{"X-Weave-Work-Item-Id": atLimit})

	require.NoError(t, turn.proxyErr)
	assert.Equal(t, atLimit, turn.callLogAttrs["work.item.id"])
}

func TestSignedTaskClaimOverridesWorkItemHeader(t *testing.T) {
	ctx := auth.WithDelegatedSession(context.Background(), &auth.DelegatedSession{SessionID: "session-1", TaskID: "task-from-claim"})

	turn := serveWorkMetadataTurn(t, ctx, map[string]string{
		"X-Weave-Work-Item-Id": "item-from-header",
		"X-Weave-Agent-Name":   "agent-a",
	})

	require.NoError(t, turn.proxyErr)
	assert.Equal(t, "task-from-claim", turn.callLogAttrs["work.item.id"])
	assert.Equal(t, "agent-a", turn.callLogAttrs["gen_ai.agent.name"], "the claim only supplies the work item")
}

func TestSignedTaskClaimWinsEvenWhenTheHeaderIsMalformed(t *testing.T) {
	ctx := auth.WithDelegatedSession(context.Background(), &auth.DelegatedSession{SessionID: "session-1", TaskID: "task-from-claim"})

	turn := serveWorkMetadataTurn(t, ctx, map[string]string{"X-Weave-Work-Item-Id": "not valid"})

	require.NoError(t, turn.proxyErr)
	assert.Equal(t, "task-from-claim", turn.callLogAttrs["work.item.id"])
}

func TestSessionTokenWithoutTaskClaimFallsBackToWorkItemHeader(t *testing.T) {
	ctx := auth.WithDelegatedSession(context.Background(), &auth.DelegatedSession{SessionID: "session-1"})

	turn := serveWorkMetadataTurn(t, ctx, map[string]string{"X-Weave-Work-Item-Id": "item-from-header"})

	require.NoError(t, turn.proxyErr)
	assert.Equal(t, "item-from-header", turn.callLogAttrs["work.item.id"])
}

func TestMalformedTaskClaimIsDroppedAndTheHeaderStaysIgnored(t *testing.T) {
	for _, claim := range []string{"task with spaces", "task\nwork.item.id=other", strings.Repeat("a", 129)} {
		ctx := auth.WithDelegatedSession(context.Background(), &auth.DelegatedSession{SessionID: "session-1", TaskID: claim})

		turn := serveWorkMetadataTurn(t, ctx, map[string]string{"X-Weave-Work-Item-Id": "item-from-header"})

		require.NoError(t, turn.proxyErr)
		assert.NotContains(t, turn.callLogAttrs, "work.item.id")
	}
}
