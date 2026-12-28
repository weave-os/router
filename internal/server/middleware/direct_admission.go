package middleware

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"weave-os/router/internal/auth"
	"weave-os/router/internal/policyregistry"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
)

var errServingFleetMismatch = errors.New("serving admission belongs to another fleet")

func prepareDirectTest(c *gin.Context, svc *auth.Service, cfg *ServingAdmissionConfig) (*policyregistry.TestPlanScope, error) {
	grant, session := c.GetHeader(policyregistry.TestPlanGrantHeader), c.GetHeader(policyregistry.TestPlanSessionHeader)
	c.Request.Header.Del(policyregistry.TestPlanGrantHeader)
	c.Request.Header.Del(policyregistry.TestPlanSessionHeader)
	policyregistry.StripServingHeaders(c.Request.Header)
	if grant == "" {
		return nil, nil
	}
	if cfg.TestPlans == nil || !cfg.TestBudgetEnabled || !directTestSurface(c.Request) {
		return nil, errors.New("internal test launch unavailable")
	}
	installation, key, _, err := svc.VerifyPlatformAPIKey(c.Request.Context(), extractToken(c))
	if err != nil {
		return nil, err
	}
	assertion, err := cfg.TestPlans.Admit(c.Request.Context(), grant, installation.ID, key.ID, session)
	if err != nil {
		return nil, err
	}
	if assertion.Admission.Target != cfg.Identity.Target {
		return nil, errors.New("test grant belongs to another fleet")
	}
	credential := extractToken(c)
	c.Request.Header.Del("Authorization")
	c.Request.Header.Del("x-api-key")
	c.Request.Header.Del("x-goog-api-key")
	c.Request.Header.Del("X-Weave-User-Email")
	c.Request.Header.Del("X-Weave-User-Name")
	c.Request.Header.Set(auth.RouterKeyHeader, credential)
	c.Request = c.Request.WithContext(policyregistry.WithServingAssertion(c.Request.Context(), assertion))
	return assertion.TestPlan, nil
}

func directAssertion(ctx context.Context, cfg *ServingAdmissionConfig, release *policyregistry.RequestRelease, installationID, keyID string, r *http.Request, body []byte) (policyregistry.ServingAssertion, time.Duration, time.Duration, error) {
	if assertion := policyregistry.ServingAssertionFromContext(ctx); assertion != nil {
		return *assertion, 0, 0, nil
	}
	session := directConversationID(r, body)
	pin, _ := ctx.Value(benchmarkKey{}).(*policyregistry.BenchmarkPin)
	if pin != nil && session != "" {
		session = "benchmark:" + pin.Activation.ID + ":" + session
	}
	decider := policyregistry.ServingAdmission{Store: cfg.Store, Release: release}
	decide := decider.Decide
	if pin != nil {
		decide = pin.Admission(decide)
	}
	var scope policyregistry.AdmissionScope
	var binding policyregistry.SessionReleaseBinding
	var err error
	started := time.Now()
	if model, selectsRouter := directRoutingModel(r, body); selectsRouter {
		scope, binding, err = cfg.Decisions.AdmitRoutingModel(ctx, installationID, keyID, session, model, decide)
	} else {
		scope, binding, err = cfg.Decisions.Admit(ctx, installationID, keyID, session, decide)
	}
	decisionTime := time.Since(started)
	if err != nil {
		return policyregistry.ServingAssertion{}, decisionTime, 0, err
	}
	if binding.Target != cfg.Identity.Target {
		return policyregistry.ServingAssertion{}, decisionTime, 0, errServingFleetMismatch
	}
	if pin != nil && (binding.ActivationID != pin.Activation.ID || binding.Selection.Binding != pin.Activation.SelectionSet) {
		return policyregistry.ServingAssertion{}, decisionTime, 0, errors.New("benchmark admission changed")
	}
	started = time.Now()
	if !release.Prepared(binding) {
		_, err = policyregistry.ResolveAdmissionBinding(ctx, cfg.Store, binding)
	}
	bindingTime := time.Since(started)
	if err != nil {
		return policyregistry.ServingAssertion{}, decisionTime, bindingTime, err
	}
	return policyregistry.ServingAssertion{APIKeyID: keyID, BodySHA256: policyregistry.Digest(body), Scope: scope, Admission: binding}, decisionTime, bindingTime, nil
}

func directRoutingModel(r *http.Request, body []byte) (router.RoutingModel, bool) {
	if r.Method != http.MethodPost {
		return "", false
	}
	model := gjson.GetBytes(body, "model").String()
	switch r.URL.Path {
	case "/v1/messages", "/v1/chat/completions", "/v1/responses", "/v1/route", "/v1/route/chat/completions", "/v1/route/responses", "/v1/route/gemini", "/v1/route/preview", "/v1/route/handoff":
	default:
		if !strings.HasPrefix(r.URL.Path, "/v1beta/models/") || (!strings.HasSuffix(r.URL.Path, ":generateContent") && !strings.HasSuffix(r.URL.Path, ":streamGenerateContent")) {
			return "", false
		}
		model, _, _ = strings.Cut(strings.TrimPrefix(r.URL.Path, "/v1beta/models/"), ":")
	}
	if model == "" {
		return router.ModelAutomatic, true
	}
	if router.IsRoutingModel(model) {
		return router.CanonicalRoutingModel(model), true
	}
	return "", false
}

const cloudCodeStreamGeneratePath = "/v1internal/rpc/streamGenerateContent"

func directConversationID(r *http.Request, body []byte) string {
	surface := requestcontext.ConversationChat
	switch r.URL.Path {
	case "/v1/messages", "/v1/messages/count_tokens", "/v1/route", "/v1/route/preview", "/v1/route/handoff":
		surface = requestcontext.ConversationAnthropic
	case "/v1/responses", "/v1/route/responses":
		surface = requestcontext.ConversationResponses
	case "/v1/route/gemini":
		surface = requestcontext.ConversationGemini
	case cloudCodeStreamGeneratePath:
		if session := requestcontext.NormalizeClientIdentifier(gjson.GetBytes(body, "request.sessionId").String()); session != "" {
			return "cloud_code_session:" + session
		}
		surface, body = requestcontext.ConversationGemini, []byte(gjson.GetBytes(body, "request").Raw)
	default:
		if strings.HasPrefix(r.URL.Path, "/v1beta/models/") {
			surface = requestcontext.ConversationGemini
		}
	}
	if upstreamGateway, ok := requestcontext.UpstreamGatewayFrom(r.Context()); ok {
		if upstreamGateway.SessionID != "" {
			return upstreamGateway.SessionID
		}
		return requestcontext.ConversationFingerprint(body, surface)
	}
	if id := requestcontext.CanonicalConversationID(r.Header, body, surface); id != "" {
		return id
	}
	return requestcontext.ConversationFingerprint(body, surface)
}

func directTestSurface(r *http.Request) bool {
	if r.Method == http.MethodGet {
		return r.URL.Path == "/v1/test-plan/validate" || r.URL.Path == "/v1/models" || r.URL.Path == "/v1/router/hmm-roster" || r.URL.Path == "/v1/display-settings"
	}
	if r.Method != http.MethodPost {
		return false
	}
	switch r.URL.Path {
	case "/v1/messages", "/v1/messages/count_tokens", "/v1/route", "/v1/route/chat/completions", "/v1/route/responses", "/v1/route/gemini", "/v1/route/preview", "/v1/chat/completions", "/v1/responses", "/v1/router/threads":
		return true
	}
	return strings.HasPrefix(r.URL.Path, "/v1beta/models/") &&
		(strings.HasSuffix(r.URL.Path, ":generateContent") || strings.HasSuffix(r.URL.Path, ":streamGenerateContent"))
}
