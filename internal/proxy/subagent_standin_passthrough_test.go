package proxy_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/hmm"
)

type standInPolicyRepoStub struct {
	mode     auth.RoutingPolicyMode
	assigned bool
}

func (s standInPolicyRepoStub) GetPolicy(_ context.Context, _ string) (auth.RoutingPolicy, error) {
	return auth.RoutingPolicy{Mode: s.mode, Revision: 1}, nil
}

func (s standInPolicyRepoStub) HasAssignment(_ context.Context, _, _ string, _ int64) (bool, error) {
	return s.assigned, nil
}

type standInSubAgentCase struct {
	name           string
	body           string
	setupCtx       func(t *testing.T, ctx context.Context) context.Context
	wantRouteCalls int
	wantModel      string
}

func standInSubAgentCases(routedModel string) []standInSubAgentCase {
	const billingSubAgentOpus = `{"model":"claude-opus-5-5","max_tokens":1024,"system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.141; cc_entrypoint=cli; cc_is_subagent=true; cch=00000;\nYou are a synthetic search agent."}],"tools":[{"name":"grep","input_schema":{"type":"object"}}],"messages":[{"role":"user","content":"find routing helpers"}]}`
	return []standInSubAgentCase{
		{
			name:           "billing marker subagent with stand-in model routes",
			body:           billingSubAgentOpus,
			wantRouteCalls: 1,
			wantModel:      routedModel,
		},
		{
			name:           "metadata subagent with stand-in model routes",
			body:           `{"model":"claude-opus-5-5","max_tokens":1024,"metadata":{"user_id":"subagent:Explore"},"tools":[{"name":"grep","input_schema":{"type":"object"}}],"messages":[{"role":"user","content":"find routing helpers"}]}`,
			wantRouteCalls: 1,
			wantModel:      routedModel,
		},
		{
			name:           "main-loop explicit opus pick still passes through",
			body:           `{"model":"claude-opus-5-5","max_tokens":1024,"tools":[{"name":"grep","input_schema":{"type":"object"}}],"messages":[{"role":"user","content":"design the architecture"}]}`,
			wantRouteCalls: 0,
			wantModel:      "claude-opus-5-5",
		},
		{
			name:           "main-loop transcript prompt with explicit opus pick still passes through",
			body:           `{"model":"claude-opus-5-5","max_tokens":1024,"tools":[{"name":"grep","input_schema":{"type":"object"}}],"messages":[{"role":"user","content":"<transcript>summarize this session</transcript>"}]}`,
			wantRouteCalls: 0,
			wantModel:      "claude-opus-5-5",
		},
		{
			name:           "subagent requesting non-stand-in model still passes through",
			body:           `{"model":"claude-sonnet-5-5","max_tokens":1024,"system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.141; cc_entrypoint=cli; cc_is_subagent=true; cch=00000;\nYou are a synthetic search agent."}],"tools":[{"name":"grep","input_schema":{"type":"object"}}],"messages":[{"role":"user","content":"find routing helpers"}]}`,
			wantRouteCalls: 0,
			wantModel:      "claude-sonnet-5-5",
		},
		{
			name: "org routing policy passthrough keeps stand-in subagent on passthrough",
			body: billingSubAgentOpus,
			setupCtx: func(t *testing.T, ctx context.Context) context.Context {
				t.Helper()
				authSvc := auth.NewService(nil, nil, nil, nil, nil, nil, time.Now).
					WithRoutingPolicies(standInPolicyRepoStub{mode: auth.RoutingPolicyPassthrough}, nil)
				out, err := authSvc.WithRoutingPolicy(ctx, "inst-passthrough")
				require.NoError(t, err)
				return out
			},
			wantRouteCalls: 0,
			wantModel:      "claude-opus-5-5",
		},
		{
			name: "blind experiment passthrough arm keeps stand-in subagent on passthrough",
			body: billingSubAgentOpus,
			setupCtx: func(_ *testing.T, ctx context.Context) context.Context {
				return context.WithValue(ctx, auth.BlindExperimentContextKey{}, auth.BlindExperimentState{
					Active: true,
					Arm:    auth.BlindExperimentArmPassthrough,
				})
			},
			wantRouteCalls: 0,
			wantModel:      "", // blind experiments suppress X-Router-Model
		},
	}
}

func TestProxyMessages_ClaudeCodeSubAgentStandIn(t *testing.T) {
	const routedModel = "claude-haiku-4-5"

	for _, tc := range standInSubAgentCases(routedModel) {
		t.Run(tc.name, func(t *testing.T) {
			fr := &fakeRouter{decision: router.Decision{
				Provider: providers.ProviderAnthropic,
				Model:    routedModel,
				Reason:   "hmm_policy:tool_execution(label=explore)",
				Metadata: &router.RoutingMetadata{Strategy: string(router.StrategyHMM)},
			}}
			svc := proxy.WithStrategyPorts(proxy.NewService(
				fr,
				dispatch.NewClients(map[string]providers.Client{providers.ProviderAnthropic: &fakeProvider{}}),
				nil,
				newFakePinStore(),
				true,
				providers.ProviderAnthropic,
				routedModel,
				nil), hmm.ServingPorts()).
				WithHMMRouter(fr)

			ctx := router.WithStrategy(authedCtx(uuid.New().String()), router.StrategyHMM)
			if tc.setupCtx != nil {
				ctx = tc.setupCtx(t, ctx)
			}
			ctx = auth.WithClientModelPassthrough(ctx)

			rec := httptest.NewRecorder()
			httpReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(""))
			require.NoError(t, svc.ProxyMessages(ctx, []byte(tc.body), rec, httpReq))

			assert.Equal(t, tc.wantRouteCalls, fr.routeCalls)
			assert.Equal(t, tc.wantModel, rec.Header().Get(requestcontext.HeaderRouterModel))
		})
	}
}
