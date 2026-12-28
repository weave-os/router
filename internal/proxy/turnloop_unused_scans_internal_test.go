package proxy

import (
	"context"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"testing"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"
	"weave-os/router/internal/translate"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// nativeBodyReads counts lookups of the native Responses body, the only way the
// turn loop can reach it.
type nativeBodyReads struct {
	context.Context
	count *int
}

func (c nativeBodyReads) Value(key any) any {
	if key == (nativeResponsesBodyContextKey{}) {
		*c.count++
	}
	return c.Context.Value(key)
}

type requestRecordingRouter struct{ requests []router.Request }

func (r *requestRecordingRouter) Route(_ context.Context, req router.Request) (router.Decision, error) {
	r.requests = append(r.requests, req)
	return router.Decision{Provider: providers.ProviderAnthropic, Model: "claude-haiku-4-5", Reason: "test"}, nil
}

func unusedScansService(routed router.Router) *Service {
	clients := dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: struct{ providers.Client }{}})
	return withHMMPorts(NewService(routed, clients, nil, nil, false, providers.ProviderAnthropic, "claude-haiku-4-5", nil))
}

func unusedScansHistory(t *testing.T, toolTurns int) *translate.RequestEnvelope {
	t.Helper()
	var body strings.Builder
	body.WriteString(`{"model":"claude-haiku-4-5","max_tokens":4096,"tools":[{"name":"Read","input_schema":{"type":"object"}}],"messages":[{"role":"user","content":"write the exporter"}`)
	for i := range toolTurns {
		fmt.Fprintf(&body, `,{"role":"assistant","content":[{"type":"tool_use","id":"t%d","name":"Read","input":{"path":"f%d.go"}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"t%d","content":"line one\nline two"}]}`, i, i, i)
	}
	body.WriteString(`]}`)
	env, err := translate.ParseAnthropic([]byte(body.String()))
	require.NoError(t, err)
	return env
}

func unusedScansContext() context.Context {
	return requestcontext.WithClientIdentity(context.Background(), requestcontext.ClientIdentity{ClientApp: requestcontext.ClientAppClaudeCode, SessionID: "synthetic-session"})
}

func unusedScansTurn(t *testing.T, svc *Service, ctx context.Context, env *translate.RequestEnvelope, reqs router.TranslationRequirements) func() {
	t.Helper()
	feats := env.RoutingFeatures()
	turn := turnRequest{Strategy: router.StrategyFromContext(ctx), APIKeyID: "synthetic-key", InstallationID: uuid.MustParse("11111111-1111-1111-1111-111111111111")}
	return func() {
		_, err := svc.runTurnLoop(ctx, env, feats, turn, "", http.Header{}, router.Request{
			RequestedModel: "claude-haiku-4-5", EnabledProviders: map[string]struct{}{providers.ProviderAnthropic: {}}, TranslationRequirements: reqs,
		})
		require.NoError(t, err)
	}
}

func TestTurnLoopReadsNativeBodyOnlyToScopeSearch(t *testing.T) {
	search := router.TranslationRequirements{Endpoint: router.EndpointAnthropicMessages, SourceFormat: router.WireFormatAnthropic, CitationsOrSearch: true}
	plain := search
	plain.CitationsOrSearch = false
	for _, tc := range []struct {
		name  string
		scope bool
		reqs  router.TranslationRequirements
		want  int
	}{
		{"scoping off", false, search, 0},
		{"no search advertised", true, plain, 0},
		{"scoping a search requirement", true, search, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := unusedScansService(&requestRecordingRouter{})
			svc.ingress.ScopedSearchRequirement = tc.scope
			svc.ingress.SearchRequirementDecayTurns = ingress.DefaultSearchRequirementDecayTurns
			reads := 0
			ctx := context.WithValue(unusedScansContext(), nativeResponsesBodyContextKey{}, []byte(`{"input":[]}`))

			unusedScansTurn(t, svc, nativeBodyReads{auth.WithClientModelPassthrough(ctx), &reads}, unusedScansHistory(t, 1), tc.reqs)()

			assert.Equal(t, tc.want, reads)
		})
	}
}

func TestPassthroughTurnAllocationsDoNotGrowWithHistory(t *testing.T) {
	svc := unusedScansService(&requestRecordingRouter{})
	ctx := auth.WithClientModelPassthrough(unusedScansContext())
	allocations := func(toolTurns int) float64 {
		return testing.AllocsPerRun(5, unusedScansTurn(t, svc, ctx, unusedScansHistory(t, toolTurns), router.TranslationRequirements{SourceFormat: router.WireFormatAnthropic}))
	}

	assert.InDelta(t, allocations(4), allocations(400), 50, "a passthrough turn reaches no policy router, so nothing should project its history")
}

func TestRoutedTurnStillCarriesTaskDomainInput(t *testing.T) {
	routed := &requestRecordingRouter{}
	svc := unusedScansService(routed)

	unusedScansTurn(t, svc, unusedScansContext(), unusedScansHistory(t, 4), router.TranslationRequirements{SourceFormat: router.WireFormatAnthropic})()

	require.Len(t, routed.requests, 1)
	require.NotNil(t, routed.requests[0].TaskDomain)
	assert.Equal(t, "write the exporter", routed.requests[0].TaskDomain.UserText)
	assert.NotEmpty(t, routed.requests[0].TaskDomain.ConversationKey)
}

func TestForceClusterForTurnSkipsTurnDetectionOutsideTheExperiment(t *testing.T) {
	ctx := unusedScansContext()
	body := []byte(`{"model":"claude-haiku-4-5","messages":[{"role":"user","content":"` + strings.Repeat("a", 4<<20) + `"}]}`)
	env, err := translate.ParseAnthropic(body)
	require.NoError(t, err)
	feats := env.RoutingFeatures()
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", nil)
	require.NoError(t, err)

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	cluster, turn, err := forceClusterForTurn(hmm.ServingPorts(), ctx, turnRequest{Strategy: router.StrategyFromContext(ctx)}, r, env, feats, "")
	runtime.ReadMemStats(&after)

	require.NoError(t, err)
	assert.Empty(t, cluster)
	assert.False(t, turn.assigned)
	assert.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(len(body)/2), "the body must not be read when no task-arm experiment is running")
}
