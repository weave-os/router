package middleware_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/api/classifier"
	"weave-os/router/internal/auth"
	"weave-os/router/internal/billing"
	"weave-os/router/internal/policyregistry"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/server/middleware"
	"weave-os/router/internal/subscriptions/entitlement"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type classifierEnrollmentTestKey struct{}

type routingModelTestRouter struct{}

func (routingModelTestRouter) Route(context.Context, router.Request) (router.Decision, error) {
	panic("routing model middleware must not invoke inference")
}

func TestRoutingModelSelectsPolicyAndPreservesRequest(t *testing.T) {
	for _, tc := range []struct {
		name            string
		model           string
		initial         router.Strategy
		available       bool
		force           bool
		target          policyregistry.ServingTarget
		plan            entitlement.Plan
		missingSnapshot bool
		missingStrategy bool
		missingPrimary  bool
		unavailable     router.Strategy
		status          int
		want            router.Strategy
	}{
		{name: "default", model: string(router.ModelAutomatic), initial: router.StrategyHMMEmbedding, status: http.StatusOK, want: router.StrategyHMMEmbedding},
		{name: "display name", model: router.ModelAutomaticDisplayName, initial: router.StrategyHMMEmbedding, status: http.StatusOK, want: router.StrategyHMMEmbedding},
		{name: "hmm", model: string(router.ModelHMM), available: true, status: http.StatusOK, want: router.StrategyHMM},
		{name: "hmm beta", model: string(router.ModelHMMBeta), available: true, status: http.StatusOK, want: router.StrategyHMMBeta},
		{name: "hmm unavailable", model: string(router.ModelHMM), status: http.StatusServiceUnavailable},
		{name: "qwen", model: string(router.ModelQwen), target: policyregistry.TargetInternal, available: true, status: http.StatusOK, want: router.StrategyHMMQwen},
		{name: "qwen unavailable", model: string(router.ModelQwen), target: policyregistry.TargetInternal, status: http.StatusServiceUnavailable},
		{name: "qwen requires internal admission", model: string(router.ModelQwen), available: true, status: http.StatusForbidden},
		{name: "qwen cannot replace an atomic classifier thread", model: string(router.ModelQwen), initial: router.StrategyLLMClassifier, available: true, status: http.StatusConflict},
		{name: "default preserves classifier enrollment", model: string(router.ModelAutomatic), initial: router.StrategyLLMClassifier, status: http.StatusOK, want: router.StrategyLLMClassifier},
		{name: "direct model unaffected", model: "gpt-6.1-sol", initial: router.StrategyHMMEmbedding, status: http.StatusOK, want: router.StrategyHMMEmbedding},
		{name: "conflicting direct pin", model: string(router.ModelHMM), available: true, force: true, status: http.StatusConflict},
		{name: "unknown router", model: "weave-missing", status: http.StatusBadRequest},
		{name: "stable cannot select alternate classifier", model: string(router.ModelHMM), initial: router.StrategyHMMEmbedding, available: true, target: policyregistry.TargetStable, status: http.StatusForbidden},
		{name: "stable cannot select qwen", model: string(router.ModelQwen), available: true, target: policyregistry.TargetStable, status: http.StatusForbidden},
		{name: "subscriber profile cannot select qwen", model: string(router.ModelQwen), available: true, target: policyregistry.TargetInternal, plan: entitlement.PlanMax, status: http.StatusForbidden},
		{name: "internal boost profile selects qwen", model: string(router.ModelQwen), available: true, target: policyregistry.TargetInternal, plan: entitlement.PlanBoost, status: http.StatusOK, want: router.StrategyHMMQwen},
		{name: "internal boost profile selects hmm", model: string(router.ModelHMM), initial: router.StrategyHMMEmbedding, available: true, target: policyregistry.TargetInternal, plan: entitlement.PlanBoost, status: http.StatusOK, want: router.StrategyHMM},
		{name: "stable boost profile cannot select qwen", model: string(router.ModelQwen), available: true, target: policyregistry.TargetStable, plan: entitlement.PlanBoost, status: http.StatusForbidden},
		{name: "internal hmm", model: string(router.ModelHMM), initial: router.StrategyHMMEmbedding, available: true, target: policyregistry.TargetInternal, status: http.StatusOK, want: router.StrategyHMM},
		{name: "internal hmm beta", model: string(router.ModelHMMBeta), initial: router.StrategyHMMEmbedding, available: true, target: policyregistry.TargetInternal, status: http.StatusOK, want: router.StrategyHMMBeta},
		{name: "hmm beta falls back to primary when absent from admitted release", model: string(router.ModelHMMBeta), available: true, target: policyregistry.TargetInternal, missingStrategy: true, status: http.StatusOK, want: router.StrategyHMM},
		{name: "stable cannot select hmm beta", model: string(router.ModelHMMBeta), available: true, target: policyregistry.TargetStable, status: http.StatusForbidden},
		{name: "hmm serves the primary classifier when the release has no beta variant", model: string(router.ModelHMM), available: true, target: policyregistry.TargetInternal, missingStrategy: true, status: http.StatusOK, want: router.StrategyHMM},
		{name: "qwen falls back to primary when absent from admitted release", model: string(router.ModelQwen), available: true, target: policyregistry.TargetInternal, missingStrategy: true, status: http.StatusOK, want: router.StrategyHMM},
		{name: "hmm is unavailable without a primary classifier", model: string(router.ModelHMM), available: true, target: policyregistry.TargetInternal, missingPrimary: true, status: http.StatusServiceUnavailable},
		{name: "qwen fallback requires a primary classifier", model: string(router.ModelQwen), available: true, target: policyregistry.TargetInternal, missingStrategy: true, missingPrimary: true, status: http.StatusServiceUnavailable},
		{name: "bootstrap readiness cannot admit qwen", model: string(router.ModelQwen), available: true, target: policyregistry.TargetInternal, missingSnapshot: true, status: http.StatusServiceUnavailable},
		{name: "decision_model", model: string(router.ModelDecision), target: policyregistry.TargetInternal, available: true, status: http.StatusOK, want: router.StrategyDecisionModel},
		{name: "decision model does not need an admitted snapshot policy", model: string(router.ModelDecision), target: policyregistry.TargetInternal, available: true, missingStrategy: true, status: http.StatusOK, want: router.StrategyDecisionModel},
		{name: "decision model unavailable without judge credential or primary", model: string(router.ModelDecision), target: policyregistry.TargetInternal, status: http.StatusServiceUnavailable},
		{name: "decision model falls back to primary without judge credential", model: string(router.ModelDecision), target: policyregistry.TargetInternal, available: true, unavailable: router.StrategyDecisionModel, status: http.StatusOK, want: router.StrategyHMM},
		{name: "self-hosted decision model needs no admission", model: string(router.ModelDecision), available: true, status: http.StatusOK, want: router.StrategyDecisionModel},
		{name: "managed decision model requires internal admission", model: string(router.ModelDecision), target: policyregistry.TargetStable, available: true, status: http.StatusForbidden},
		{name: "subscriber profile cannot select decision model", model: string(router.ModelDecision), available: true, target: policyregistry.TargetInternal, plan: entitlement.PlanMax, status: http.StatusForbidden},
		{name: "stable default remains available", model: string(router.ModelAutomatic), initial: router.StrategyHMMEmbedding, target: policyregistry.TargetStable, status: http.StatusOK, want: router.StrategyHMMEmbedding},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			engine := gin.New()
			body := `{"model":"` + tc.model + `","messages":[{"role":"user","content":"hello"}]}`
			engine.POST("/v1/messages", middleware.WithClassifierThread(&proxy.Service{}, func(strategy router.Strategy) bool {
				require.Contains(t, []router.Strategy{router.StrategyHMM, router.StrategyHMMBeta, router.StrategyHMMQwen, router.StrategyDecisionModel}, strategy)
				return tc.available && strategy != tc.unavailable
			}), func(c *gin.Context) {
				require.Equal(t, tc.want, router.StrategyFromContext(c.Request.Context()))
				retained, err := io.ReadAll(c.Request.Body)
				require.NoError(t, err)
				require.Equal(t, body, string(retained))
				selection := router.StrategySelectionFromContext(c.Request.Context())
				model, selected := selection.RoutingModel, selection.RoutingModelSelected()
				require.Equal(t, router.IsRoutingModel(tc.model), selected)
				if selected {
					require.Equal(t, router.CanonicalRoutingModel(tc.model), model)
				}
				c.Status(http.StatusOK)
			})
			ctx := router.WithStrategy(context.Background(), tc.initial)
			if tc.target != "" {
				identity := requestcontext.ServingIdentity{Target: string(tc.target), ReleaseID: "reviewed-release", BindingID: "reviewed-binding", CredentialIdentity: "test-principal", Plan: string(tc.plan)}
				ctx = requestcontext.WithServingIdentity(ctx, identity)
				if !tc.missingSnapshot {
					snapshot := &policyregistry.Snapshot{Routers: map[router.Strategy]router.Router{}}
					if !tc.missingPrimary {
						snapshot.Routers[router.StrategyHMM] = routingModelTestRouter{}
					}
					if !tc.missingStrategy {
						snapshot.Routers[router.StrategyHMMBeta] = routingModelTestRouter{}
						snapshot.Routers[router.StrategyHMMQwen] = routingModelTestRouter{}
					}
					ctx = policyregistry.WithServingSnapshot(ctx, snapshot)
				}
			}
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", strings.NewReader(body))
			if tc.force {
				req.Header.Set(requestcontext.ForceModelHeader, "gpt-6.1-sol")
			}
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, req)
			require.Equal(t, tc.status, recorder.Code, recorder.Body.String())
		})
	}
}

func TestBetaRoutingModelServesOnlyOnTheBetaChannel(t *testing.T) {
	for _, tc := range []struct {
		target policyregistry.ServingTarget
		status int
	}{
		{target: policyregistry.TargetBeta, status: http.StatusOK},
		{target: policyregistry.TargetStable, status: http.StatusMisdirectedRequest},
		{target: policyregistry.TargetInternal, status: http.StatusMisdirectedRequest},
		{status: http.StatusMisdirectedRequest},
	} {
		t.Run(string(tc.target), func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			engine := gin.New()
			engine.POST("/v1/messages", middleware.WithClassifierThread(&proxy.Service{}, func(router.Strategy) bool { return true }), func(c *gin.Context) {
				selection := router.StrategySelectionFromContext(c.Request.Context())
				require.Equal(t, router.ModelAutomatic, selection.RoutingModel)
				require.Equal(t, router.StrategyHMMEmbedding, selection.Effective())
				c.Status(http.StatusOK)
			})
			ctx := router.WithStrategy(context.Background(), router.StrategyHMMEmbedding)
			if tc.target != "" {
				ctx = requestcontext.WithServingIdentity(ctx, requestcontext.ServingIdentity{Target: string(tc.target), ReleaseID: "reviewed-release", BindingID: "reviewed-binding", CredentialIdentity: "test-principal"})
			}
			body := `{"model":"` + string(router.ModelAutoBeta) + `","messages":[{"role":"user","content":"hello"}]}`
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", strings.NewReader(body)))
			require.Equal(t, tc.status, recorder.Code, recorder.Body.String())
			if tc.status == http.StatusMisdirectedRequest {
				require.Contains(t, recorder.Body.String(), "misdirected_serving_channel")
			}
		})
	}
}

func TestClassifierThreadsRemainExplicitlyEnrolled(t *testing.T) {
	gin.SetMode(gin.TestMode)
	installation := uuid.New()
	store := &threadEndpointStore{}
	sessions, err := proxy.NewClassifierSessions(proxy.ClassifierSessionConfig{
		Release: "llm-classifier-v1.0.0", ReleaseSHA256: strings.Repeat("a", 64),
		SelectionPolicySHA256: strings.Repeat("b", 64), SigningKey: []byte(strings.Repeat("k", 32)),
		InstallationIDs: []uuid.UUID{installation},
	}, store, unusedThreadClassifier{})
	require.NoError(t, err)
	svc := proxy.WithDeps(&proxy.Service{}, proxy.Deps{Routing: &proxy.RoutingDeps{ClassifierSessions: sessions}})
	ctx := context.WithValue(context.Background(), requestcontext.InstallationIDContextKey{}, installation.String())
	ctx = context.WithValue(ctx, requestcontext.APIKeyIDContextKey{}, "test-credential")
	engine := gin.New()
	engine.POST("/v1/router/threads", classifier.StartThreadHandler(svc))
	for _, path := range []string{"/v1/messages", "/v1/responses"} {
		engine.POST(path, middleware.WithClassifierThread(svc, proxy.NewRoutingCatalog(svc).PolicyStrategyAvailable), func(c *gin.Context) {
			strategy := router.StrategyFromContext(c.Request.Context())
			if _, enrolled := c.Request.Context().Value(classifierEnrollmentTestKey{}).(bool); enrolled {
				require.Equal(t, router.StrategyLLMClassifier, strategy)
			} else {
				require.Equal(t, router.StrategyHMMEmbedding, strategy)
			}
			c.Status(http.StatusOK)
		})
	}
	startRequest := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/router/threads", strings.NewReader(`{"new_chat_id":"`+uuid.NewString()+`"}`))
	startResponse := httptest.NewRecorder()
	engine.ServeHTTP(startResponse, startRequest)
	require.Equal(t, http.StatusOK, startResponse.Code, startResponse.Body.String())
	var ticket struct {
		Token string `json:"thread_token"`
	}
	require.NoError(t, json.Unmarshal(startResponse.Body.Bytes(), &ticket))
	for _, path := range []string{"/v1/messages", "/v1/responses"} {
		for _, token := range []string{"", "forged", ticket.Token} {
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, path, strings.NewReader(`{"model":"`+string(router.ModelAutomatic)+`"}`))
			if token != "" {
				req.Header.Set(requestcontext.ClassifierThreadHeader, token)
			}
			if token == ticket.Token {
				req = req.WithContext(context.WithValue(req.Context(), classifierEnrollmentTestKey{}, true))
			}
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, req)
			want := http.StatusOK
			if token == "forged" {
				want = http.StatusConflict
			}
			if token == ticket.Token {
				want = http.StatusOK
			}
			require.Equal(t, want, recorder.Code, recorder.Body.String())
		}
	}
}

func TestRoutingModelReadsGeminiURLModel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	body := `{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`
	engine.POST("/v1beta/models/:modelAction", middleware.WithClassifierThread(&proxy.Service{}, func(router.Strategy) bool { return true }), func(c *gin.Context) {
		require.Equal(t, router.StrategyHMMQwen, router.StrategyFromContext(c.Request.Context()))
		selection := router.StrategySelectionFromContext(c.Request.Context())
		model, selected := selection.RoutingModel, selection.RoutingModelSelected()
		require.True(t, selected)
		require.Equal(t, router.ModelQwen, model)
		c.Status(http.StatusOK)
	})
	identity := requestcontext.ServingIdentity{Target: string(policyregistry.TargetInternal), ReleaseID: "reviewed-release", BindingID: "reviewed-binding", CredentialIdentity: "test-principal"}
	ctx := requestcontext.WithServingIdentity(context.Background(), identity)
	ctx = policyregistry.WithServingSnapshot(ctx, &policyregistry.Snapshot{Routers: map[router.Strategy]router.Router{router.StrategyHMMQwen: routingModelTestRouter{}}})
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1beta/models/"+string(router.ModelQwen)+":generateContent", strings.NewReader(body))
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, req)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
}

func TestRoutingModelGeminiURLOverridesBodyAndRejectsForceHeader(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, bodyModel := range []string{string(router.ModelAutomatic), string(router.ModelHMM), "upstream-model-fixture"} {
		for _, forced := range []bool{false, true} {
			t.Run(string(bodyModel)+"/force="+fmt.Sprint(forced), func(t *testing.T) {
				engine := gin.New()
				engine.POST("/v1beta/models/:modelAction", middleware.WithClassifierThread(&proxy.Service{}, func(router.Strategy) bool { return true }), func(c *gin.Context) {
					require.False(t, forced, "a routing selector cannot bypass conflicting force headers through body.model")
					require.Equal(t, router.StrategyHMMQwen, router.StrategyFromContext(c.Request.Context()))
					selection := router.StrategySelectionFromContext(c.Request.Context())
					model, selected := selection.RoutingModel, selection.RoutingModelSelected()
					require.True(t, selected)
					require.Equal(t, router.ModelQwen, model)
					c.Status(http.StatusOK)
				})
				identity := requestcontext.ServingIdentity{Target: string(policyregistry.TargetInternal), ReleaseID: "reviewed-release", BindingID: "reviewed-binding", CredentialIdentity: "test-principal"}
				ctx := requestcontext.WithServingIdentity(context.Background(), identity)
				ctx = policyregistry.WithServingSnapshot(ctx, &policyregistry.Snapshot{Routers: map[router.Strategy]router.Router{router.StrategyHMMQwen: routingModelTestRouter{}}})
				body := `{"model":"` + string(bodyModel) + `","contents":[{"role":"user","parts":[{"text":"hello"}]}]}`
				request := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1beta/models/"+string(router.ModelQwen)+":generateContent", strings.NewReader(body))
				if forced {
					request.Header.Set(requestcontext.ForceModelHeader, "gpt-6.1-sol")
				}
				response := httptest.NewRecorder()
				engine.ServeHTTP(response, request)
				if forced {
					require.Equal(t, http.StatusConflict, response.Code, response.Body.String())
					require.Contains(t, response.Body.String(), "routing_model_conflicts_with_force_model")
				} else {
					require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				}
			})
		}
	}
}

func TestModelPassthroughHeaderServesClientSelectedModels(t *testing.T) {
	for _, tc := range []struct {
		name   string
		model  string
		header string
		want   bool
	}{
		{name: "selected upstream model", model: "claude-opus-5-5", header: "1", want: true},
		{name: "automatic routing model still routes", model: string(router.ModelAutomatic), header: "1"},
		{name: "missing model still routes", header: "1"},
		{name: "without opt in", model: "claude-opus-5-5"},
		{name: "other header value", model: "claude-opus-5-5", header: "true"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			engine := gin.New()
			engine.POST("/v1/messages", middleware.WithClassifierThread(&proxy.Service{}, nil), func(c *gin.Context) {
				require.Equal(t, tc.want, auth.ClientModelPassthroughFrom(c.Request.Context()))
				require.Equal(t, tc.want, auth.RoutingPassthroughFrom(c.Request.Context()))
				c.Status(http.StatusOK)
			})
			body := `{"messages":[{"role":"user","content":"hello"}]}`
			if tc.model != "" {
				body = `{"model":"` + tc.model + `","messages":[{"role":"user","content":"hello"}]}`
			}
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(body))
			if tc.header != "" {
				req.Header.Set(middleware.ModelPassthroughHeader, tc.header)
			}
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, req)
			require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
		})
	}
}

func TestCodexClientSelectedModelPassthrough(t *testing.T) {
	for _, tc := range []struct {
		name    string
		model   string
		headers map[string]string
		want    bool
	}{
		{
			name:    "passthrough header passes through launched Codex model",
			model:   "gpt-6.3-astra",
			headers: map[string]string{middleware.ModelPassthroughHeader: "1"},
			want:    true,
		},
		{
			name:    "catalog header passes through launched Codex model without reinstall",
			model:   "gpt-6.3-astra",
			headers: map[string]string{"X-Weave-Codex-Model-Catalog": "1"},
			want:    true,
		},
		{
			name:    "weave-auto still routes with catalog header",
			model:   string(router.ModelAutomatic),
			headers: map[string]string{"X-Weave-Codex-Model-Catalog": "1"},
			want:    false,
		},
		{
			name:    "codex-auto-review still routes with passthrough header",
			model:   "codex-auto-review",
			headers: map[string]string{middleware.ModelPassthroughHeader: "1"},
			want:    false,
		},
		{
			name:    "codex-auto-review still routes with catalog header",
			model:   "codex-auto-review",
			headers: map[string]string{"X-Weave-Codex-Model-Catalog": "1"},
			want:    false,
		},
		{
			name:    "gpt-daybreak automatic model still routes with passthrough header",
			model:   "gpt-daybreak-blue-latest",
			headers: map[string]string{middleware.ModelPassthroughHeader: "1"},
			want:    false,
		},
		{
			name:  "legacy Codex install without passthrough or catalog header still routes",
			model: "gpt-6.3-astra",
			want:  false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			engine := gin.New()
			engine.POST("/v1/responses", middleware.WithClassifierThread(&proxy.Service{}, nil), func(c *gin.Context) {
				require.Equal(t, tc.want, auth.ClientModelPassthroughFrom(c.Request.Context()))
				require.Equal(t, tc.want, auth.RoutingPassthroughFrom(c.Request.Context()))
				c.Status(http.StatusOK)
			})
			body := `{"model":"` + tc.model + `","input":[{"type":"message","role":"user","content":"edit this site"}]}`
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", strings.NewReader(body))
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, req)
			require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
		})
	}
}

func TestModelPassthroughKeepsSubscriptionFundingGates(t *testing.T) {
	for _, reason := range []billing.SubscriptionOnlyReason{billing.SubscriptionOnlyLinkedFirst, billing.SubscriptionOnlyCreditsDepleted} {
		t.Run(string(reason), func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			engine := gin.New()
			engine.POST("/v1/messages", func(c *gin.Context) {
				c.Request = c.Request.WithContext(billing.WithSubscriptionOnly(c.Request.Context(), reason))
			}, middleware.WithClassifierThread(&proxy.Service{}, nil), func(c *gin.Context) {
				got, _ := billing.SubscriptionOnlyReasonFromContext(c.Request.Context())
				require.Equal(t, reason, got)
				require.True(t, auth.ClientModelPassthroughFrom(c.Request.Context()))
				c.Status(http.StatusOK)
			})
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"claude-opus-5-5","messages":[{"role":"user","content":"hello"}]}`))
			req.Header.Set(middleware.ModelPassthroughHeader, "1")
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, req)
			require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
		})
	}
}

func TestAutoEfficientRequiresManagedServingAdmission(t *testing.T) {
	for _, tc := range []struct {
		name    string
		managed bool
		status  int
	}{
		{name: "unmanaged worker refuses auto-efficient", status: http.StatusForbidden},
		{name: "managed stable worker serves auto-efficient on the admitted strategy", managed: true, status: http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			engine := gin.New()
			body := `{"model":"` + string(router.ModelAutoEfficient) + `","messages":[{"role":"user","content":"hello"}]}`
			engine.POST("/v1/messages", middleware.WithClassifierThread(&proxy.Service{}, func(router.Strategy) bool { return true }), func(c *gin.Context) {
				selection := router.StrategySelectionFromContext(c.Request.Context())
				require.Equal(t, router.StrategyHMMEmbedding, selection.Strategy)
				require.Equal(t, router.ModelAutoEfficient, selection.RoutingModel)
				c.Status(http.StatusOK)
			})
			ctx := router.WithStrategy(context.Background(), router.StrategyHMMEmbedding)
			if tc.managed {
				ctx = requestcontext.WithServingIdentity(ctx, requestcontext.ServingIdentity{Target: string(policyregistry.TargetStable), ReleaseID: "reviewed-release", BindingID: "reviewed-binding", CredentialIdentity: "test-principal"})
			}
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/messages", strings.NewReader(body)))
			require.Equal(t, tc.status, recorder.Code, recorder.Body.String())
			if tc.status == http.StatusForbidden {
				require.Contains(t, recorder.Body.String(), "routing_model_not_permitted")
			}
		})
	}
}
