package proxy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strconv"

	"github.com/tidwall/sjson"

	"weave-os/router/internal/billing"
	"weave-os/router/internal/credentials"
	"weave-os/router/internal/dispatch"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/routingpolicy"
	"weave-os/router/internal/sse"
	"weave-os/router/internal/translate"
)

type preludeBuffer = dispatch.PreludeBuffer

func newPreludeBuffer(w http.ResponseWriter) *preludeBuffer { return dispatch.NewPreludeBuffer(w) }

func committed(b *dispatch.PreludeBuffer) bool {
	if b == nil {
		return false
	}
	return b.Committed()
}

func (s *Service) shouldFailover(ctx context.Context) bool {
	if s.credentials.BYOKOnly {
		return false
	}
	keys := credentials.ExternalKeysFromContext(ctx)
	if creds := credentials.CredentialsFromContext(ctx); creds != nil && (creds.Source != requestcontext.SourceBYOK || len(keys) == 0) {
		return false
	}
	if len(keys) == 0 {
		return true
	}
	return len(credentials.GatewayProviders(keys)) == 0 && weaveCreditsCanFundFailover(ctx)
}

func weaveCreditsCanFundFailover(ctx context.Context) bool {
	return !billing.WeaveCreditsDeniedFromContext(ctx) && !credentials.PaidCapacityUnfunded(ctx) && !paidFallbackForbidden(ctx)
}

func (s *Service) resolveBindingsForDispatch(ctx context.Context, decision router.Decision) []catalog.ProviderBinding {
	req := dispatch.BindingRequest{
		Decision:   decision,
		ImageCount: requestcontext.RequestImageCountFromContext(ctx),
		UserForced: routingpolicy.IsUserForcedReason(decision.Reason),
		ForceModel: decision.UserForcedModel(),
		Health:     s.engine.BindingHealth(),
		Log:        observability.FromContext(ctx),
	}
	if s.shouldFailover(ctx) && s.credentials.KeyedProviders != nil {
		req.DeploymentKeyedProviders = s.credentials.KeyedProviders
		req.SubscriptionServes = credentials.ManagedSubscriptionCanServe(ctx, decision.Provider, decision.Model) && s.supportsSubscriptionTransport(decision.Provider)
		req.Excluded = s.excludedProvidersForRequest(ctx)
		req.CustomerKeyedProviders = credentials.UsableBYOKProviders(ctx)
		req.CallerFundedProviders = maps.Clone(req.CustomerKeyedProviders)
		if req.SubscriptionServes {
			if req.CallerFundedProviders == nil {
				req.CallerFundedProviders = make(map[string]struct{})
			}
			req.CallerFundedProviders[decision.Provider] = struct{}{}
		}
	}
	return dispatch.OrderedBindings(req)
}

func flushBufferedIfPresent(w http.ResponseWriter, err error) {
	flushUpstreamErrorRendered(w, err, nil)
}

func flushUpstreamErrorAsOpenAI(w http.ResponseWriter, err error) {
	flushUpstreamErrorRendered(w, err, translate.AnthropicErrorAsOpenAI)
}

func flushUpstreamErrorRendered(w http.ResponseWriter, err error, render func([]byte) []byte) {
	var resp *providers.UpstreamErrorResponse
	if !errors.As(err, &resp) || isContextOverflow(err) {
		return
	}
	body := resp.Body
	if render != nil {
		body = render(body)
	}
	body = attributedErrorBody(body, err)
	rewritten := !bytes.Equal(body, resp.Body)
	copyReplayedErrorHeaders(w.Header(), resp.Headers, rewritten)
	if rewritten {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(resp.Status)
	_, _ = w.Write(body)
}

func copyReplayedErrorHeaders(dst, upstream http.Header, bodyRewritten bool) {
	for k, vs := range upstream {
		canon := http.CanonicalHeaderKey(k)
		if _, hop := providers.HopByHopHeaders[canon]; hop || canon == "Content-Length" {
			continue
		}
		if bodyRewritten && (canon == "Content-Encoding" || canon == "Content-Type") {
			continue
		}
		for _, v := range vs {
			dst.Add(k, v)
		}
	}
}

type sseErrorFrame struct {
	fallbackBody      string
	prefix            string
	translateUpstream func([]byte) []byte
	classifiedBody    func(ingress.DispatchErrorClass) []byte
}

var (
	anthropicSSEErrorFrame = sseErrorFrame{
		fallbackBody:      `{"type":"error","error":{"type":"api_error","message":""}}`,
		prefix:            "event: error\ndata: ",
		translateUpstream: translate.OpenAIToAnthropicError,
		classifiedBody:    anthropicErrorFrameBody,
	}
	openAISSEErrorFrame = sseErrorFrame{
		fallbackBody:      `{"error":{"message":"","type":"server_error","code":"upstream_error"}}`,
		prefix:            "data: ",
		translateUpstream: translate.AnthropicErrorAsOpenAI,
		classifiedBody:    openAIErrorFrameBody,
	}
)

func emitAnthropicSSEErrorEvent(sink http.ResponseWriter, err error) error {
	return emitSSEErrorEvent(sink, err, anthropicSSEErrorFrame)
}

func emitOpenAISSEErrorEvent(sink http.ResponseWriter, err error) error {
	return emitSSEErrorEvent(sink, err, openAISSEErrorFrame)
}

func emitSSEErrorEvent(sink http.ResponseWriter, err error, frame sseErrorFrame) error {
	var resp *providers.UpstreamErrorResponse
	status := http.StatusBadGateway
	body, _ := sjson.SetBytes([]byte(frame.fallbackBody), "error.message", attributedStreamFailure(err))
	switch cls, classified := ClassifyDispatchError(err); {
	case classified && cls.Kind == ingress.DispatchErrorContextWindowExceeded:
		status = cls.Status
		body = frame.classifiedBody(cls)
	case errors.As(err, &resp):
		status = resp.Status
		body = attributedErrorBody(frame.translateUpstream(resp.Body), err)
	case classified:
		status = cls.Status
		body = frame.classifiedBody(cls)
	}
	_, _ = sink.Write([]byte(frame.prefix))
	_, _ = sse.WriteJSONChunk(sink, body)
	_, _ = sink.Write([]byte("\n\n"))
	if f, ok := sink.(http.Flusher); ok {
		f.Flush()
	}
	return &providers.UpstreamStatusError{Status: status, Cause: err}
}

func anthropicErrorFrameBody(cls ingress.DispatchErrorClass) []byte {
	return []byte(fmt.Sprintf(`{"type":"error","error":{"type":%q,"message":%q}}`,
		errorFrameType(cls), cls.Message))
}

func openAIErrorFrameBody(cls ingress.DispatchErrorClass) []byte {
	code := ingress.OpenAIErrorCode(cls.Kind)
	if code == "" {
		code = "upstream_error"
	}
	return []byte(fmt.Sprintf(`{"error":{"message":%q,"type":%q,"code":%q}}`,
		cls.Message, errorFrameType(cls), code))
}

func errorFrameType(cls ingress.DispatchErrorClass) string {
	if cls.Kind.IsClientError() {
		return "invalid_request_error"
	}
	return "api_error"
}

func flushUpstreamErrorAsAnthropic(w http.ResponseWriter, err error) {
	var resp *providers.UpstreamErrorResponse
	if !errors.As(err, &resp) || isContextOverflow(err) {
		return
	}
	body := attributedErrorBody(translate.OpenAIToAnthropicError(resp.Body), err)
	copyReplayedErrorHeaders(w.Header(), resp.Headers, !bytes.Equal(body, resp.Body))
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.Status)
	_, _ = w.Write(body)
}

func attemptIdxLabel(i int) string {
	return strconv.Itoa(i)
}
