package server_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/billing"
	"weave-os/router/internal/conversation"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/router/policy"
	"weave-os/router/internal/router/sessionpin"
	"weave-os/router/internal/server"
	"weave-os/router/internal/telemetry"
	"weave-os/router/internal/timing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

const (
	keyLookupDelay   = 30 * time.Millisecond
	balanceDelay     = 20 * time.Millisecond
	preparationDelay = 5 * time.Millisecond
	routingDelay     = 345 * time.Millisecond
	headerDelay      = 40 * time.Millisecond
	outputDelay      = 60 * time.Millisecond
	streamDelay      = 100 * time.Millisecond
	debitDelay       = 15 * time.Millisecond
	recordDelay      = 5 * time.Millisecond
	uploadDelay      = 25 * time.Millisecond
)

const tracedAnswer = "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"synthetic\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"claude-sonnet-4-5\",\"content\":[],\"usage\":{\"input_tokens\":11,\"output_tokens\":0}}}\n\n" +
	"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
	"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"traced answer\"}}\n\n" +
	"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
	"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":4}}\n\n" +
	"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"

type slowKeyRepo struct{ readKeyRepo }

func (r slowKeyRepo) GetActiveByHashWithInstallation(ctx context.Context, hash string) (*auth.APIKey, *auth.Installation, error) {
	time.Sleep(keyLookupDelay)
	return r.readKeyRepo.GetActiveByHashWithInstallation(ctx, hash)
}

type servedInstallations struct{ auth.InstallationRepository }

func (servedInstallations) MarkFirstRequestServed(context.Context, string) error { return nil }

type slowBillingRepo struct {
	billing.Repo
	balanceMicros int64
	debits        int
}

func (r *slowBillingRepo) GetBalance(context.Context, string) (int64, error) {
	time.Sleep(balanceDelay)
	return r.balanceMicros, nil
}

func (r *slowBillingRepo) DebitInference(context.Context, billing.DebitParams) (int64, error) {
	time.Sleep(debitDelay)
	r.debits++
	return r.balanceMicros, nil
}

func (*slowBillingRepo) HasActiveOverride(context.Context, string) (bool, error) { return false, nil }

func (*slowBillingRepo) GetAPIKeySpend(context.Context, string) (int64, *int64, bool, error) {
	return 0, nil, true, nil
}

func (*slowBillingRepo) GetOrgMonthlySpendAndLimit(context.Context, string) (int64, *int64, error) {
	return 0, nil, nil
}

type slowRecords struct {
	sessionpin.Store
	delay time.Duration
	calls []string
}

func (r *slowRecords) wait(call string) {
	time.Sleep(r.delay)
	r.calls = append(r.calls, call)
}

func (r *slowRecords) Get(context.Context, [sessionpin.SessionKeyLen]byte, string) (sessionpin.Pin, bool, error) {
	r.wait("read session")
	return sessionpin.Pin{}, false, nil
}

func (r *slowRecords) Consume(context.Context, [sessionpin.SessionKeyLen]byte, string, router.Strategy) (sessionpin.Pin, bool, error) {
	r.wait("consume continuation")
	return sessionpin.Pin{}, false, nil
}

func (r *slowRecords) Upsert(context.Context, sessionpin.Pin) error {
	r.wait("write session")
	return nil
}

func (r *slowRecords) UpdateUsage(context.Context, [sessionpin.SessionKeyLen]byte, string, sessionpin.Usage) error {
	r.wait("write usage")
	return nil
}

func (r *slowRecords) UpdateTokenizerCalibration(context.Context, [sessionpin.SessionKeyLen]byte, string, router.Strategy, sessionpin.TokenizerCalibration) error {
	r.wait("write calibration")
	return nil
}

func (r *slowRecords) ClaimFirstRoutedPrompt(context.Context, string) (bool, error) {
	r.wait("claim first prompt")
	return false, nil
}

func (*slowRecords) ReleaseFirstRoutedPrompt(context.Context, string) error { return nil }

func (r *slowRecords) InsertInferenceAttempt(context.Context, telemetry.InsertInferenceAttemptParams) error {
	r.wait("write attempt")
	return nil
}

type slowRouter struct{}

func (slowRouter) Route(context.Context, router.Request) (router.Decision, error) {
	time.Sleep(routingDelay)
	return router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-sonnet-4-5", Reason: "synthetic"}, nil
}

type slowProvider struct{}

func (slowProvider) Proxy(ctx context.Context, _ router.Decision, _ providers.PreparedRequest, w http.ResponseWriter, _ *http.Request) error {
	attempt := timing.BeginUpstream(ctx)
	defer attempt.End()
	time.Sleep(headerDelay)
	attempt.StampUpstreamHeaders()
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	time.Sleep(outputDelay)
	attempt.MarkSemanticOutput()
	if _, err := w.Write([]byte(tracedAnswer)); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(streamDelay):
		return nil
	}
}

func (slowProvider) Passthrough(context.Context, providers.PreparedRequest, http.ResponseWriter, *http.Request) error {
	return providers.ErrNotImplemented
}

type slowPreparation struct{ *proxy.Service }

func (s slowPreparation) ProxyMessages(ctx context.Context, body []byte, w http.ResponseWriter, r *http.Request) error {
	time.Sleep(preparationDelay)
	return s.Service.ProxyMessages(ctx, body, w, r)
}

func slowMessagesEngine(t *testing.T, repo *slowBillingRepo, records *slowRecords) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	keys := slowKeyRepo{readKeyRepo{
		installation: &auth.Installation{ID: uuid.NewString(), ExternalID: "org-synthetic", WeaveCreditInferenceEnabled: true},
		scopes:       map[string]auth.APIKeyScope{"rk_synthetic": auth.ScopeRouting},
	}}
	authSvc := auth.NewService(servedInstallations{}, keys, nil, nil, auth.NoOpAPIKeyCache{}, nil, time.Now)
	billingSvc := billing.NewService(repo)
	clients := dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: slowProvider{}})
	executor, err := dispatch.NewExecutor(clients, dispatch.WithAttemptSink(proxy.NewAttemptSink(records, nil)))
	require.NoError(t, err)
	svc := proxy.WithDeps(
		proxy.WithStrategyPorts(proxy.NewService(slowRouter{}, clients, nil, records, false, "", "", nil), hmm.ServingPorts()),
		proxy.Deps{
			Telemetry:                proxy.TelemetryDeps{Clock: time.Now, Billing: billingSvc},
			Conversation:             conversation.Config{FirstRoutedPromptClaimer: records},
			Dispatch:                 &dispatch.Config{Executor: executor},
			DeploymentKeyedProviders: map[string]struct{}{providers.ProviderAnthropic: {}},
			Routing:                  &proxy.RoutingDeps{Strategies: []policy.StrategySpec{{Strategy: router.DefaultStrategy, Router: slowRouter{}}}},
		},
	)
	engine := gin.New()
	services := proxyServices(svc)
	services.Messages = slowPreparation{svc}
	server.RegisterWithFeatures(engine, authSvc, services, nil, server.DeploymentModeManaged, billingSvc, nil, nil, nil, server.Features{CustomerFunding: credentials.RequestHasCustomerFunding})
	return engine
}

type tracedResponse struct {
	*httptest.ResponseRecorder
	durations map[string]time.Duration
	flags     map[string]bool
}

type slowUpload struct{ io.Reader }

func (u slowUpload) Read(p []byte) (int, error) {
	n, err := u.Reader.Read(p)
	if err == io.EOF {
		time.Sleep(uploadDelay)
	}
	return n, err
}

const messagesTurn = `{"model":"claude-sonnet-4-5","stream":true,"max_tokens":4096,"messages":[{"role":"user","content":"synthetic turn"}]}`

func serveTracedTurn(t *testing.T, engine *gin.Engine, tracing bool, clientTimeout time.Duration) tracedResponse {
	t.Helper()
	return serveTraced(t, engine, tracing, clientTimeout, "/v1/messages", strings.NewReader(messagesTurn))
}

func serveTraced(t *testing.T, engine *gin.Engine, tracing bool, clientTimeout time.Duration, path string, body io.Reader) tracedResponse {
	t.Helper()
	served := tracedResponse{ResponseRecorder: httptest.NewRecorder(), durations: map[string]time.Duration{}, flags: map[string]bool{}}
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), clientTimeout)
		defer cancel()
		ended := tracetest.NewSpanRecorder()
		sampler := sdktrace.NeverSample()
		if tracing {
			sampler = sdktrace.AlwaysSample()
		}
		tracer := sdktrace.NewTracerProvider(sdktrace.WithSampler(sampler), sdktrace.WithSpanProcessor(ended)).Tracer("synthetic")
		ctx, serverSpan := tracer.Start(ctx, "POST "+path)
		request := httptest.NewRequestWithContext(ctx, http.MethodPost, path, body)
		request.Header.Set(auth.RouterKeyHeader, "rk_synthetic")
		engine.ServeHTTP(served, request)
		serverSpan.End()
		synctest.Wait()
		for _, span := range ended.Ended() {
			for _, attr := range span.Attributes() {
				name, isCriticalPath := strings.CutPrefix(string(attr.Key), "router.critical_path.")
				if isCriticalPath {
					served.durations[name] = time.Duration(attr.Value.AsInt64())
					served.flags[name] = attr.Value.AsBool()
				}
			}
		}
	})
	return served
}

func TestMessagesRouteAttributesInjectedDelays(t *testing.T) {
	repo := &slowBillingRepo{balanceMicros: 50_000_000}
	served := serveTracedTurn(t, slowMessagesEngine(t, repo, &slowRecords{}), true, time.Minute)
	require.Equal(t, http.StatusOK, served.Code, served.Body.String())
	require.Contains(t, served.Body.String(), "traced answer")

	preDispatch := keyLookupDelay + balanceDelay + preparationDelay + routingDelay
	require.True(t, served.flags["dispatched"])
	require.Equal(t, preDispatch, served.durations["pre_dispatch_ns"])
	require.Equal(t, keyLookupDelay, served.durations["pre_dispatch.stage.auth_ns"])
	require.Equal(t, balanceDelay, served.durations["pre_dispatch.stage.billing_ns"])
	require.Equal(t, routingDelay, served.durations["pre_dispatch.stage.selection_ns"])
	require.Zero(t, served.durations["pre_dispatch_unattributed_ns"])
	require.Equal(t, preparationDelay, served.durations["pre_dispatch_coarse_ns"], "an unnamed wait must stay visible instead of inflating coverage")
	unexplained := served.durations["pre_dispatch_unattributed_ns"] + served.durations["pre_dispatch_coarse_ns"]
	require.LessOrEqual(t, unexplained, preDispatch*5/100)

	require.Equal(t, preDispatch+headerDelay+outputDelay, served.durations["first_output_ns"])
	require.Equal(t, streamDelay, served.durations["total.stage.streaming_ns"])
	require.Equal(t, debitDelay, served.durations["total.stage.settlement_ns"])
	require.Equal(t, preDispatch+headerDelay+outputDelay+streamDelay+debitDelay, served.durations["total_ns"])
	require.Zero(t, served.durations["dropped_intervals"])
}

func TestMessagesRouteExplainsTimeSpentOnItsOwnRecords(t *testing.T) {
	records := &slowRecords{delay: recordDelay}
	served := serveTracedTurn(t, slowMessagesEngine(t, &slowBillingRepo{balanceMicros: 50_000_000}, records), true, time.Minute)
	require.Equal(t, http.StatusOK, served.Code, served.Body.String())
	require.Subset(t, records.calls, []string{"read session", "claim first prompt", "write attempt"})

	require.Equal(t, preparationDelay, served.durations["pre_dispatch_coarse_ns"], "record keeping before dispatch must have its own stage: %v", records.calls)
	require.Zero(t, served.durations["total_unattributed_ns"], "record keeping after dispatch must have its own stage: %v", records.calls)
	require.GreaterOrEqual(t, served.durations["pre_dispatch.stage.bookkeeping_ns"], recordDelay)
	require.Greater(t, served.durations["total.stage.bookkeeping_ns"], served.durations["pre_dispatch.stage.bookkeeping_ns"])
}

func TestMessagesRouteSeparatesClientUploadFromRouterWork(t *testing.T) {
	engine := slowMessagesEngine(t, &slowBillingRepo{balanceMicros: 50_000_000}, &slowRecords{})
	served := serveTraced(t, engine, true, time.Minute, "/v1/messages", slowUpload{strings.NewReader(messagesTurn)})
	require.Equal(t, http.StatusOK, served.Code, served.Body.String())
	require.Equal(t, uploadDelay, served.durations["pre_dispatch.stage.request_read_ns"])
	require.Zero(t, served.durations["pre_dispatch.stage.admission_ns"], "a slow client upload is not admission work")
	require.Equal(t, preparationDelay, served.durations["pre_dispatch_coarse_ns"])
}

func TestEveryRequestFormatReportsBodyStages(t *testing.T) {
	for path, body := range map[string]string{
		"/v1/messages":         messagesTurn,
		"/v1/chat/completions": `{"model":"gpt-5","stream":true,"messages":[{"role":"user","content":"synthetic turn"}]}`,
		"/v1/responses":        `{"model":"gpt-5","stream":true,"input":[{"role":"user","content":[{"type":"input_text","text":"synthetic turn"}]}]}`,
		"/v1beta/models/gemini-3-pro-preview:streamGenerateContent": `{"contents":[{"role":"user","parts":[{"text":"synthetic turn"}]}]}`,
	} {
		t.Run(path, func(t *testing.T) {
			engine := slowMessagesEngine(t, &slowBillingRepo{balanceMicros: 50_000_000}, &slowRecords{})
			served := serveTraced(t, engine, true, time.Minute, path, strings.NewReader(body))
			for _, stage := range []string{"request_read", "request_parsing", "request_analysis"} {
				require.Contains(t, served.durations, "total.stage."+stage+"_ns", "status %d: %s", served.Code, served.Body.String())
			}
		})
	}
}

func TestMessagesRouteReportsRefusalWithoutDispatch(t *testing.T) {
	repo := &slowBillingRepo{balanceMicros: -1}
	served := serveTracedTurn(t, slowMessagesEngine(t, repo, &slowRecords{}), true, time.Minute)
	require.Equal(t, http.StatusPaymentRequired, served.Code, served.Body.String())
	require.False(t, served.flags["dispatched"])
	require.Equal(t, keyLookupDelay+balanceDelay, served.durations["pre_dispatch_ns"])
	require.Equal(t, served.durations["total_ns"], served.durations["pre_dispatch_ns"])
	require.Zero(t, served.durations["pre_dispatch_unattributed_ns"])
	for _, unmeasured := range []string{"first_output_ns", "pre_dispatch.stage.selection_ns", "total.stage.transport_ns"} {
		require.NotContains(t, served.durations, unmeasured, "a stage that never ran is absent, not zero")
	}
}

func TestMessagesRouteTracingKeepsResponsesAndCharges(t *testing.T) {
	const cutMidStream = 520 * time.Millisecond
	for name, clientTimeout := range map[string]time.Duration{"completed": time.Minute, "client left mid-stream": cutMidStream} {
		t.Run(name, func(t *testing.T) {
			untracedRepo, tracedRepo := &slowBillingRepo{balanceMicros: 50_000_000}, &slowBillingRepo{balanceMicros: 50_000_000}
			untraced := serveTracedTurn(t, slowMessagesEngine(t, untracedRepo, &slowRecords{}), false, clientTimeout)
			traced := serveTracedTurn(t, slowMessagesEngine(t, tracedRepo, &slowRecords{}), true, clientTimeout)
			require.Empty(t, untraced.durations)
			require.NotEmpty(t, traced.durations)
			require.Equal(t, untraced.Code, traced.Code)
			require.Equal(t, untraced.Body.String(), traced.Body.String())
			require.Equal(t, untracedRepo.debits, tracedRepo.debits)
		})
	}
}
