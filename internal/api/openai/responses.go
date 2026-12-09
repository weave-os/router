package openai

import (
	"context"
	"io"
	"net/http"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/server/middleware"

	"github.com/gin-gonic/gin"
)

type Responses interface {
	ProxyOpenAIResponses(ctx context.Context, body []byte, w http.ResponseWriter, r *http.Request) error
}

func ResponsesHandler(svc Responses, authSvc *auth.Service, vocab ingress.ErrorVocabulary) gin.HandlerFunc {
	return func(c *gin.Context) {
		log := observability.FromGin(c)

		body, err := io.ReadAll(io.LimitReader(c.Request.Body, requestcontext.MaxRequestBodyBytes+1))
		if err != nil {
			log.Debug("Failed to read request body", "err", err)
			writeOpenAIError(c, http.StatusBadRequest, "invalid_request_error", "Failed to read request body.")
			return
		}
		if len(body) > requestcontext.MaxRequestBodyBytes {
			writeOpenAIError(c, http.StatusRequestEntityTooLarge, "invalid_request_error", "Request body too large.")
			return
		}
		if err := ingress.ValidateResponsesRequest(body); err != nil {
			writeRequestValidationError(c, log, vocab, err)
			return
		}
		observability.LogServerProxyRequestShape(c, body)
		defer observability.RecordServerProxyResponseID(c)()

		identity := requestcontext.ClientIdentityFromHeaders(c.Request.Header)
		identity.DeviceID = requestcontext.CodexInstallationID(c.Request.Header, body)
		ctx := requestcontext.WithClientIdentity(c.Request.Context(), identity)
		ctx = auth.ResolveUserFromContext(ctx, authSvc, middleware.InstallationFrom(c), middleware.APIKeyFrom(c), requestcontext.CallerFrom(ctx))
		ctx, err = auth.ResolveRoutingAssignment(ctx, authSvc, middleware.InstallationFrom(c), requestcontext.CallerFrom(ctx))
		if err != nil {
			log.Error("Failed to resolve routing assignment", "installation_id", middleware.InstallationFrom(c).ID, "err", err)
			c.Header("Retry-After", "1")
			writeOpenAIError(c, http.StatusServiceUnavailable, "api_error", "Routing policy temporarily unavailable.")
			return
		}
		c.Request = c.Request.WithContext(ctx)

		if err := svc.ProxyOpenAIResponses(c.Request.Context(), body, c.Writer, c.Request); err != nil {
			cls, ok := vocab.Classify(err)
			if ok && cls.Kind == ingress.DispatchErrorUpstreamStatus {
				if c.Writer.Written() {
					return
				}
				writeOpenAIError(c, cls.Status, "api_error", cls.Message)
				return
			}
			if c.Writer.Written() {
				log.Error("Proxy failed mid-stream", "err", err)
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
				writeOpenAIErrorWithCode(c, cls.Status, openAIErrorType(cls), cls.Message, ingress.OpenAIErrorCode(cls.Kind))
				return
			}
			log.Error("Proxy failed", "err", err)
			writeOpenAIError(c, http.StatusBadGateway, "api_error", vocab.TerminalMessage(err))
			return
		}
	}
}
