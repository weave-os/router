package gemini

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/httpbody"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/jsonpath"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/observability/logsafe"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/server/middleware"
	"weave-os/router/internal/timing"

	"github.com/gin-gonic/gin"
)

const (
	generateContentSuffix       = ":generateContent"
	streamGenerateContentSuffix = ":streamGenerateContent"
)

type GenerateContent interface {
	ProxyGeminiGenerateContent(ctx context.Context, body []byte, w http.ResponseWriter, r *http.Request) error
}

func GenerateContentHandler(svc GenerateContent, authSvc *auth.Service, vocab ingress.ErrorVocabulary) gin.HandlerFunc {
	return func(c *gin.Context) {
		timing.PathFrom(c.Request.Context()).PrepareUntilDispatch()
		log := observability.FromGin(c)

		modelAction := c.Param("modelAction")
		model, stream, ok := splitModelAction(modelAction)
		if !ok {
			writeGeminiError(c, http.StatusNotFound, "INVALID_ARGUMENT",
				fmt.Sprintf("Unknown action %q: expected :generateContent or :streamGenerateContent.", modelAction))
			return
		}

		body, err := httpbody.Read(c.Request.Context(), c.Request.Body)
		if err != nil {
			log.Debug("Failed to read request body", "err", err)
			writeGeminiError(c, http.StatusBadRequest, "INVALID_ARGUMENT", "Failed to read request body.")
			return
		}
		if len(body) > requestcontext.MaxRequestBodyBytes {
			writeGeminiError(c, http.StatusRequestEntityTooLarge, "INVALID_ARGUMENT", "Request body too large.")
			return
		}

		body, err = injectModelAndStream(body, model, stream)
		if err != nil {
			log.Debug("Failed to inject Gemini synthetic fields", "err", err)
			writeGeminiError(c, http.StatusBadRequest, "INVALID_ARGUMENT", "Request body must be a JSON object.")
			return
		}

		ctx := requestcontext.WithClientIdentity(c.Request.Context(), requestcontext.ClientIdentityFromHeaders(c.Request.Header))
		ctx = auth.ResolveUserFromContext(ctx, authSvc, middleware.InstallationFrom(c), middleware.APIKeyFrom(c), requestcontext.CallerFrom(ctx))
		ctx, err = auth.ResolveRoutingAssignment(ctx, authSvc, middleware.InstallationFrom(c), requestcontext.CallerFrom(ctx))
		if err != nil {
			log.Error("Failed to resolve routing assignment", "installation_id", middleware.InstallationFrom(c).ID, "err", err)
			c.Header("Retry-After", "1")
			writeGeminiError(c, http.StatusServiceUnavailable, "UNAVAILABLE", "Routing policy temporarily unavailable.")
			return
		}
		c.Request = c.Request.WithContext(ctx)

		if err := svc.ProxyGeminiGenerateContent(c.Request.Context(), body, c.Writer, c.Request); err != nil {
			cls, ok := vocab.Classify(err)
			if ok && cls.Kind == ingress.DispatchErrorUpstreamStatus {
				if c.Writer.Written() {
					return
				}
				writeGeminiError(c, cls.Status, "UPSTREAM_ERROR", cls.Message)
				return
			}
			if c.Writer.Written() {
				log.Error("Proxy failed mid-stream", "err", logsafe.Error(err))
				return
			}
			if errors.Is(err, ingress.ErrGeminiCrossFormatUnsupported) {
				writeGeminiError(c, http.StatusNotImplemented, "UNIMPLEMENTED", "Cross-format request not supported by the upstream Gemini provider.")
				return
			}
			if ok {
				ingress.LogDispatchErrorClass(log, cls, err)
				if cls.RetryAfter {
					c.Header("Retry-After", "1")
				}
				if cls.NoClientRetry {
					c.Header("x-should-retry", "false")
				}
				writeGeminiError(c, cls.Status, geminiErrorStatus(cls), cls.Message)
				return
			}
			log.Error("Gemini proxy failed", "err", logsafe.Error(err))
			writeGeminiError(c, http.StatusBadGateway, "UPSTREAM_ERROR", vocab.TerminalMessage(err))
		}
	}
}

func splitModelAction(modelAction string) (model string, stream bool, ok bool) {
	switch {
	case strings.HasSuffix(modelAction, streamGenerateContentSuffix):
		model = strings.TrimSuffix(modelAction, streamGenerateContentSuffix)
		stream = true
	case strings.HasSuffix(modelAction, generateContentSuffix):
		model = strings.TrimSuffix(modelAction, generateContentSuffix)
	default:
		return "", false, false
	}
	if model == "" {
		return "", false, false
	}
	return model, stream, true
}

func injectModelAndStream(body []byte, model string, stream bool) ([]byte, error) {
	if err := ingress.ValidateJSONObject(body); err != nil {
		return nil, err
	}
	out, err := jsonpath.SetBytes(body, "model", model)
	if err != nil {
		return nil, err
	}
	out, err = jsonpath.SetBytes(out, "stream", stream)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func geminiErrorStatus(cls ingress.DispatchErrorClass) string {
	if cls.Refusal != nil {
		return cls.Refusal.GeminiStatus()
	}
	switch cls.Kind {
	case ingress.DispatchErrorNotImplemented:
		return "UNIMPLEMENTED"
	case ingress.DispatchErrorProviderNotConfigured:
		return "FAILED_PRECONDITION"
	case ingress.DispatchErrorRequestNotJSONObject, ingress.DispatchErrorContextWindowExceeded, ingress.DispatchErrorToolSchemaTooLarge, ingress.DispatchErrorGeminiGenerationConfigAmbiguous:
		return "INVALID_ARGUMENT"
	case ingress.DispatchErrorNoEligibleProvider:
		return "FAILED_PRECONDITION"
	case ingress.DispatchErrorInvalidRoutingKnobs, ingress.DispatchErrorPlanOverrideRejected:
		return "INVALID_ARGUMENT"
	case ingress.DispatchErrorHMMUnavailable, ingress.DispatchErrorDecisionModelUnavailable, ingress.DispatchErrorPolicyUnavailable, ingress.DispatchErrorClusterUnavailable, ingress.DispatchErrorPlanUnresolvable:
		return "UNAVAILABLE"
	default:
		return "UPSTREAM_ERROR"
	}
}

func writeGeminiError(c *gin.Context, status int, errStatus, message string) {
	c.AbortWithStatusJSON(status, gin.H{
		"error": gin.H{
			"code":    status,
			"message": message,
			"status":  errStatus,
		},
	})
}
