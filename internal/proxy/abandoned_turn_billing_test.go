package proxy_test

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"syscall"
	"testing"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/hmm"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const abandonedBillingAnthropicModel = "claude-sonnet-4-6"

const abandonedBillingAnthropicStart = "event: message_start\n" +
	`data: {"type":"message_start","message":{"id":"msg_1","role":"assistant","model":"claude-sonnet-4-6","content":[],"usage":{"input_tokens":12,"output_tokens":1,"cache_read_input_tokens":4}}}` +
	"\n\n"

const abandonedBillingAnthropicStartWithoutUsage = "event: message_start\n" +
	`data: {"type":"message_start","message":{"id":"msg_1","role":"assistant","model":"claude-sonnet-4-6","content":[]}}` +
	"\n\n"

const abandonedBillingAnthropicText = "event: content_block_start\n" +
	`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}` +
	"\n\n" +
	"event: content_block_delta\n" +
	`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial answer"}}` +
	"\n\n"

const abandonedBillingAnthropicComplete = "event: message_delta\n" +
	`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}` +
	"\n\n" +
	"event: message_stop\n" +
	`data: {"type":"message_stop"}` +
	"\n\n"

type abandonedBillingProxyCall func(*proxy.Service, context.Context, []byte, http.ResponseWriter, *http.Request) error

func TestAbandonBillsReportedUsageAcrossProxySurfaces(t *testing.T) {
	tests := []struct {
		name     string
		provider string
		model    string
		body     string
		path     string
		call     abandonedBillingProxyCall
		write    func(http.ResponseWriter)
	}{
		{
			name:     "Anthropic Messages",
			provider: providers.ProviderAnthropic,
			model:    abandonedBillingAnthropicModel,
			body:     `{"model":"claude-sonnet-4-6","stream":true,"messages":[{"role":"user","content":"hi"}]}`,
			path:     "/v1/messages",
			call:     (*proxy.Service).ProxyMessages,
			write:    writeAbandonedBillingAnthropicStream,
		},
		{
			name:     "OpenAI chat routed to Anthropic",
			provider: providers.ProviderAnthropic,
			model:    abandonedBillingAnthropicModel,
			body:     `{"model":"auto","stream":true,"messages":[{"role":"user","content":"hi"}]}`,
			path:     "/v1/chat/completions",
			call:     (*proxy.Service).ProxyOpenAIChatCompletion,
			write:    writeAbandonedBillingAnthropicStream,
		},
		{
			name:     "OpenAI Responses routed to Anthropic",
			provider: providers.ProviderAnthropic,
			model:    abandonedBillingAnthropicModel,
			body:     `{"model":"auto","stream":true,"input":[{"role":"user","content":"hi"}]}`,
			path:     "/v1/responses",
			call:     (*proxy.Service).ProxyOpenAIResponses,
			write:    writeAbandonedBillingAnthropicStream,
		},
		{
			name:     "Gemini",
			provider: providers.ProviderGoogle,
			model:    "gemini-2.5-pro",
			body:     `{"model":"gemini-2.5-pro","stream":true,"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`,
			path:     "/v1beta/models/gemini-2.5-pro:streamGenerateContent",
			call:     (*proxy.Service).ProxyGeminiGenerateContent,
			write: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, "data: "+`{"candidates":[{"content":{"role":"model","parts":[{"text":"partial answer"}]}}],"usageMetadata":{"promptTokenCount":12,"candidatesTokenCount":1,"totalTokenCount":13,"cachedContentTokenCount":4}}`+"\n\n")
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			ctx = context.WithValue(ctx, requestcontext.ExternalIDContextKey{}, "org-test")
			repo := &capturingBillingRepo{}
			upstream := &fakeProvider{
				proxyErr: context.Canceled,
				proxyResponse: func(w http.ResponseWriter) {
					tt.write(w)
					cancel()
				},
			}
			svc := abandonedBillingService(tt.provider, tt.model, upstream, repo)
			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, tt.path, strings.NewReader(tt.body))

			_ = tt.call(svc, ctx, []byte(tt.body), rec, req)

			debits := repo.recordedDebits()
			require.Len(t, debits, 1, "reported upstream usage must be billed once")
			assert.Equal(t, tt.model, debits[0].RouterModel)
			assert.Positive(t, debits[0].NotionalCostMicros)
		})
	}
}

func TestAbandonBillingNegativeCases(t *testing.T) {
	tests := []struct {
		name         string
		upstreamErr  error
		cancelClient bool
		frames       string
		wantDebits   int
	}{
		{
			name:         "canceled before usage",
			upstreamErr:  context.Canceled,
			cancelClient: true,
			frames:       abandonedBillingAnthropicStartWithoutUsage + abandonedBillingAnthropicText,
		},
		{
			name:        "unexpected EOF without client cancellation",
			upstreamErr: io.ErrUnexpectedEOF,
			frames:      abandonedBillingAnthropicStart + abandonedBillingAnthropicText,
		},
		{
			name:       "completed stream",
			frames:     abandonedBillingAnthropicStart + abandonedBillingAnthropicText + abandonedBillingAnthropicComplete,
			wantDebits: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			ctx = context.WithValue(ctx, requestcontext.ExternalIDContextKey{}, "org-test")
			repo := &capturingBillingRepo{}
			upstream := &fakeProvider{
				proxyErr: tt.upstreamErr,
				proxyResponse: func(w http.ResponseWriter) {
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, tt.frames)
					if tt.cancelClient {
						cancel()
					}
				},
			}
			svc := abandonedBillingService(providers.ProviderAnthropic, abandonedBillingAnthropicModel, upstream, repo)
			body := `{"model":"claude-sonnet-4-6","stream":true,"messages":[{"role":"user","content":"hi"}]}`

			_ = svc.ProxyMessages(ctx, []byte(body), httptest.NewRecorder(),
				httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(body)))

			assert.Len(t, repo.recordedDebits(), tt.wantDebits)
		})
	}
}

func TestAbandonBillingWithCanceledRequestErrors(t *testing.T) {
	const messagesBody = `{"model":"claude-sonnet-4-6","stream":true,"messages":[{"role":"user","content":"hi"}]}`
	const chatBody = `{"model":"auto","stream":true,"messages":[{"role":"user","content":"hi"}]}`

	brokenPipe := &net.OpError{
		Op:  "write",
		Net: "tcp",
		Err: os.NewSyscallError("write", syscall.EPIPE),
	}
	tests := []struct {
		name        string
		call        abandonedBillingProxyCall
		path        string
		body        string
		proxyErr    error
		cancelCause error
		wantDebits  int
	}{
		{
			name:       "Messages downstream broken pipe",
			call:       (*proxy.Service).ProxyMessages,
			path:       "/v1/messages",
			body:       messagesBody,
			proxyErr:   brokenPipe,
			wantDebits: 1,
		},
		{
			name:       "OpenAI chat downstream broken pipe",
			call:       (*proxy.Service).ProxyOpenAIChatCompletion,
			path:       "/v1/chat/completions",
			body:       chatBody,
			proxyErr:   brokenPipe,
			wantDebits: 1,
		},
		{
			name:        "idle watchdog cancellation cause",
			call:        (*proxy.Service).ProxyMessages,
			path:        "/v1/messages",
			body:        messagesBody,
			proxyErr:    context.Canceled,
			cancelCause: providers.ErrUpstreamIdleTimeout,
		},
		{
			name:     "output stall watchdog error",
			call:     (*proxy.Service).ProxyMessages,
			path:     "/v1/messages",
			body:     messagesBody,
			proxyErr: fmt.Errorf("stream: %w", providers.ErrUpstreamOutputStall),
		},
		{
			name:     "real upstream 500",
			call:     (*proxy.Service).ProxyMessages,
			path:     "/v1/messages",
			body:     messagesBody,
			proxyErr: &providers.UpstreamStatusError{Status: http.StatusInternalServerError},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(context.Background())
			defer cancel(nil)
			ctx = context.WithValue(ctx, requestcontext.ExternalIDContextKey{}, "org-test")
			repo := &capturingBillingRepo{}
			upstream := &fakeProvider{
				proxyErr: tt.proxyErr,
				proxyResponse: func(w http.ResponseWriter) {
					writeAbandonedBillingAnthropicStream(w)
					cancel(tt.cancelCause)
				},
			}
			svc := abandonedBillingService(providers.ProviderAnthropic, abandonedBillingAnthropicModel, upstream, repo)
			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, tt.path, strings.NewReader(tt.body))

			_ = tt.call(svc, ctx, []byte(tt.body), rec, req)

			assert.Len(t, repo.recordedDebits(), tt.wantDebits)
		})
	}
}

func abandonedBillingService(provider, model string, upstream *fakeProvider, repo *capturingBillingRepo) *proxy.Service {
	return proxy.WithDeps(proxy.WithStrategyPorts(proxy.NewService(
		&fakeRouter{decision: router.Decision{Provider: provider, Model: model}},
		dispatch.NewClients(map[string]providers.Client{provider: upstream}),
		nil, nil, false, provider, model, nil), hmm.ServingPorts()),
		proxy.Deps{Telemetry: proxy.TelemetryDeps{Billing: billing.NewService(repo)}})
}

func writeAbandonedBillingAnthropicStream(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = io.WriteString(w, abandonedBillingAnthropicStart+abandonedBillingAnthropicText)
}

func TestAbandonBillingJSONUsageBoundary(t *testing.T) {
	const body = `{"model":"claude-sonnet-4-6","stream":false,"messages":[{"role":"user","content":"hi"}]}`
	const start = `{"type":"message","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":`
	for _, tc := range []struct {
		name, tail string
		rows       int
	}{
		{"partial_input", "123", 0},
		{"partial_output", `1234,"output_tokens":56`, 0},
		{"usage_complete", `1234,"output_tokens":567}`, 1},
		{"body_complete", `1234,"output_tokens":567}}`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.WithValue(t.Context(), requestcontext.ExternalIDContextKey{}, "org-test"))
			defer cancel()
			repo := &capturingBillingRepo{}
			up := &fakeProvider{proxyErr: context.Canceled, proxyResponse: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, start+tc.tail)
				cancel()
			}}
			svc := abandonedBillingService(providers.ProviderAnthropic, abandonedBillingAnthropicModel, up, repo)
			err := svc.ProxyMessages(ctx, []byte(body), httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(body)))
			require.Error(t, err)
			rows := repo.recordedDebits()
			require.Len(t, rows, tc.rows)
			if tc.rows > 0 {
				price, ok := catalog.PriceFor(providers.ProviderAnthropic, abandonedBillingAnthropicModel)
				require.True(t, ok)
				want := catalog.USDToMicros(
					catalog.EffectiveInputCost(1234, 0, 0, price, providers.ProviderAnthropic, catalog.UsageModifiers{}) +
						catalog.EffectiveOutputCost(1234, 567, price, catalog.UsageModifiers{}))
				require.Equal(t, want, rows[0].NotionalCostMicros)
			}
		})
	}
}
