package proxy_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/breaker"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/router/sessionpin"
)

// timedWriter records when each client write lands, so a test can tell how
// long the client saw nothing.
type timedWriter struct {
	mu     sync.Mutex
	header http.Header
	status int
	writes []timedWrite
}

type timedWrite struct {
	at   time.Time
	data string
}

func newTimedWriter() *timedWriter { return &timedWriter{header: http.Header{}} }

func (w *timedWriter) Header() http.Header { return w.header }
func (w *timedWriter) WriteHeader(code int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.status == 0 {
		w.status = code
	}
}
func (w *timedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.status == 0 {
		w.status = http.StatusOK
	}
	w.writes = append(w.writes, timedWrite{at: time.Now(), data: string(p)})
	return len(p), nil
}
func (w *timedWriter) Flush() {}

func (w *timedWriter) snapshot() []timedWrite {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]timedWrite(nil), w.writes...)
}

func (w *timedWriter) body() string {
	var b strings.Builder
	for _, wr := range w.snapshot() {
		b.WriteString(wr.data)
	}
	return b.String()
}

func (w *timedWriter) bytesBefore(t time.Time) string {
	var b strings.Builder
	for _, wr := range w.snapshot() {
		if wr.at.Before(t) {
			b.WriteString(wr.data)
		}
	}
	return b.String()
}

// probeProvider streams one scripted chat/completions SSE attempt per call and
// reports whether the writer chain armed the output-stall watchdog.
type probeProvider struct {
	mu       sync.Mutex
	armed    []bool
	attempts []probeAttempt
	calls    int
	textAt   time.Time
}

type probeAttempt struct {
	frames []probeFrame
	err    error
}

type probeFrame struct {
	data  string
	sleep time.Duration
	text  bool
}

func (p *probeProvider) nextAttempt() probeAttempt {
	p.mu.Lock()
	defer p.mu.Unlock()
	attempt := p.attempts[min(p.calls, len(p.attempts)-1)]
	p.calls++
	return attempt
}

func (p *probeProvider) callCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func (p *probeProvider) Proxy(ctx context.Context, _ router.Decision, _ providers.PreparedRequest, w http.ResponseWriter, _ *http.Request) error {
	attempt := p.nextAttempt()
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	armed := false
	if a, ok := w.(providers.OutputProgressArmer); ok {
		armed = a.ArmOutputProgress(func() {})
	}
	p.mu.Lock()
	p.armed = append(p.armed, armed)
	p.mu.Unlock()
	for _, f := range attempt.frames {
		if f.sleep > 0 {
			select {
			case <-time.After(f.sleep):
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if f.text {
			p.mu.Lock()
			p.textAt = time.Now()
			p.mu.Unlock()
		}
		if _, err := w.Write([]byte(f.data)); err != nil {
			return err
		}
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
	}
	return attempt.err
}

func (p *probeProvider) Passthrough(context.Context, providers.PreparedRequest, http.ResponseWriter, *http.Request) error {
	return providers.ErrNotImplemented
}

func compatChunk(delta, finish string) string {
	return "data: " + `{"id":"chatcmpl-up","object":"chat.completion.chunk","model":"` + goldenCompatWire + `","choices":[{"index":0,"delta":` + delta + `,"finish_reason":` + finish + `}]}` + "\n\n"
}

func reasoningFrames(gap time.Duration) []probeFrame {
	return []probeFrame{
		{data: ": OPENROUTER PROCESSING\n\n"},
		{data: compatChunk(`{"role":"assistant","content":""}`, "null"), sleep: gap},
		{data: compatChunk(`{"reasoning_content":"thinking 1"}`, "null"), sleep: gap},
		{data: compatChunk(`{"reasoning_content":"thinking 2"}`, "null"), sleep: gap},
		{data: compatChunk(`{"reasoning_content":"thinking 3"}`, "null"), sleep: gap},
	}
}

// reasoningThenText models a reasoning model on an OpenAI-compatible upstream:
// keepalive comments and reasoning-only deltas for a while, then the answer.
func reasoningThenText(gap time.Duration) probeAttempt {
	usage := "data: " + `{"id":"chatcmpl-up","object":"chat.completion.chunk","model":"` + goldenCompatWire + `","choices":[],"usage":{"prompt_tokens":12,"completion_tokens":7,"total_tokens":19}}` + "\n\n"
	answer := probeFrame{data: compatChunk(`{"content":"hi"}`, "null") + compatChunk(`{}`, `"stop"`) + usage + "data: [DONE]\n\n", sleep: gap, text: true}
	return probeAttempt{frames: append(reasoningFrames(gap), answer)}
}

// reasoningThenReset reasons past several heartbeat intervals and then loses
// the connection before any output, a failure the dispatcher may still retry.
func reasoningThenReset(gap time.Duration) probeAttempt {
	return probeAttempt{frames: reasoningFrames(gap), err: errors.New("upstream connection reset")}
}

func newProbeService(t *testing.T, keepalive time.Duration, attempts []probeAttempt, providerNames ...string) (*proxy.Service, map[string]*probeProvider) {
	t.Helper()
	h := &goldenHarness{clock: &goldenClock{now: goldenEpoch}, rec: &goldenRecorder{calls: map[string]int{}}}
	h.telemetry = &goldenTelemetry{rec: h.rec, rows: make(chan struct{}, 64)}
	h.pins = &goldenPinStore{clock: h.clock, rec: h.rec, pins: map[string]sessionpin.Pin{}}
	probes := map[string]*probeProvider{}
	providerMap := map[string]providers.Client{}
	available := map[string]struct{}{}
	for _, name := range providerNames {
		p := &probeProvider{attempts: attempts}
		probes[name] = p
		providerMap[name] = p
		available[name] = struct{}{}
	}
	executor, err := dispatch.NewExecutor(dispatch.NewClients(providerMap),
		dispatch.WithAttemptSink(proxy.NewAttemptSink(h.telemetry, nil)),
		dispatch.WithClock(h.clock.Now),
		dispatch.WithSleep(h.clock.Sleep))
	require.NoError(t, err)
	auxiliary := policy.DefaultRegistry().FixedCatalogTargetSet(available)
	for id := range catalog.RoutingTargetSet(available) {
		auxiliary[id] = struct{}{}
	}
	plans, err := policy.NewPlanResolver(policy.DefaultRegistry(), policy.NewResolver(
		auxiliary, available, func(m catalog.Model) string { return m.ID }, policy.ProviderPolicy{}))
	require.NoError(t, err)
	rt := &goldenRouter{decisions: []router.Decision{goldenCompatDecision}, rec: h.rec}
	svc := proxy.WithDeps(proxy.WithStrategyPorts(proxy.NewService(rt, dispatch.NewClients(providerMap), nil, h.pins, false,
		providers.ProviderAnthropic, "claude-haiku-4-5", h.telemetry), hmm.ServingPorts()),
		proxy.Deps{Telemetry: proxy.TelemetryDeps{Clock: h.clock.Now, Billing: billing.NewService(&goldenBilling{rec: h.rec})}}).
		WithDeploymentKeyedProviders(available).
		WithProviderOverloaded(false, breaker.New(breaker.Defaults(), h.clock.Now)).
		WithRetrySleep(h.clock.Sleep).
		WithInferenceExecutor(executor).
		WithInferencePlans(plans).
		WithInferenceDeployment(policy.DeploymentPolicyConfig{AvailableProviders: available}).
		WithIngress(ingress.New(keepalive))
	return svc, probes
}

func serveProbe(t *testing.T, svc *proxy.Service) *timedWriter {
	t.Helper()
	ctx := context.WithValue(context.Background(), requestcontext.APIKeyIDContextKey{}, "golden-key")
	ctx = context.WithValue(ctx, requestcontext.InstallationIDContextKey{}, goldenInstallationID)
	ctx = context.WithValue(ctx, requestcontext.ExternalIDContextKey{}, "golden-org")
	body := goldenResponsesBody(true)
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := newTimedWriter()
	require.NoError(t, goldenIngressSurfaces[ingressResponses].serve(svc, ctx, []byte(body), w, req))
	return w
}

// A Responses client on an OpenAI-compatible chat upstream sees response.created
// and then nothing while the model reasons: reasoning is held until text starts,
// and the output-stall watchdog is not armed on this path. Codex drops the
// stream after 300s without a parsed SSE event (comments do not count), so long
// reasoning on a committed stream surfaces as response.in_progress heartbeats.
// With one binding the prelude is sent before dispatch and the stream stays
// uncommitted until output, so no heartbeat is written there (see
// TestResponsesReasoningHeartbeatLeavesPreOutputRescueUnchanged).
func TestResponsesReasoningOnlyUpstreamKeepsClientAlive(t *testing.T) {
	for _, tc := range []struct {
		name      string
		keepalive time.Duration
		providers []string
		wantBeats bool
	}{
		{"heartbeat_off_one_binding", 0, []string{providers.ProviderFireworks}, false},
		{"heartbeat_off_two_bindings", 0, []string{providers.ProviderFireworks, providers.ProviderOpenRouter}, false},
		{"heartbeat_on_one_binding_uncommitted", 100 * time.Millisecond, []string{providers.ProviderFireworks}, false},
		{"heartbeat_on_two_bindings", 100 * time.Millisecond, []string{providers.ProviderFireworks, providers.ProviderOpenRouter}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, probes := newProbeService(t, tc.keepalive, []probeAttempt{reasoningThenText(150 * time.Millisecond)}, tc.providers...)
			w := serveProbe(t, svc)
			p := probes[providers.ProviderFireworks]
			require.Equal(t, []bool{false}, p.armed, "the chat-to-Responses writer chain does not arm the output-stall watchdog")
			before := w.bytesBefore(p.textAt)
			require.Equal(t, 1, strings.Count(before, "event: response.created\n"))
			require.NotContains(t, before, "thinking", "reasoning is held until output starts")
			beats := strings.Count(before, "event: response.in_progress\n")
			if tc.wantBeats {
				require.GreaterOrEqual(t, beats, 2, "reasoning progress reaches the client as heartbeats:\n%s", before)
			} else {
				require.Zero(t, beats)
			}
			require.Contains(t, w.body(), "thinking 1thinking 2thinking 3")
			require.Contains(t, w.body(), "event: response.completed\n")
		})
	}
}

type probeOutcome struct {
	calls     int
	completed bool
	failed    bool
}

func runResetThenAnswer(t *testing.T, keepalive time.Duration, providerNames ...string) probeOutcome {
	t.Helper()
	gap := 150 * time.Millisecond
	svc, probes := newProbeService(t, keepalive, []probeAttempt{reasoningThenReset(gap), reasoningThenText(gap)}, providerNames...)
	w := serveProbe(t, svc)
	body := w.body()
	out := probeOutcome{
		completed: strings.Contains(body, "event: response.completed\n"),
		failed:    strings.Contains(body, "event: response.failed\n"),
	}
	for _, p := range probes {
		out.calls += p.callCount()
	}
	require.Equal(t, 1, strings.Count(body, "event: response.created\n"))
	return out
}

// A heartbeat must never be the write that commits the client stream: while
// the attempt is uncommitted the dispatcher can still replace it after a
// pre-output failure, so turning the heartbeat on leaves every rescue outcome
// unchanged.
func TestResponsesReasoningHeartbeatLeavesPreOutputRescueUnchanged(t *testing.T) {
	for _, tc := range []struct {
		name      string
		providers []string
		want      probeOutcome
	}{
		{"prelude_sent_one_binding_retries", []string{providers.ProviderFireworks}, probeOutcome{calls: 2, completed: true}},
		{"committed_at_first_byte_two_bindings", []string{providers.ProviderFireworks, providers.ProviderOpenRouter}, probeOutcome{calls: 1, failed: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, runResetThenAnswer(t, 0, tc.providers...), "baseline without heartbeat")
			require.Equal(t, tc.want, runResetThenAnswer(t, 100*time.Millisecond, tc.providers...), "heartbeat on")
		})
	}
}
