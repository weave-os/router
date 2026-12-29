package openai

import (
	"context"
	"net/http"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/httpbody"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/observability/logsafe"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/server/middleware"
	"weave-os/router/internal/timing"

	"github.com/gin-gonic/gin"
)

type ChatCompletions interface {
	ProxyOpenAIChatCompletion(ctx context.Context, body []byte, w http.ResponseWriter, r *http.Request) error
}

func ChatCompletionHandler(svc ChatCompletions, authSvc *auth.Service, vocab ingress.ErrorVocabulary) gin.HandlerFunc {
	return func(c *gin.Context) {
		timing.PathFrom(c.Request.Context()).PrepareUntilDispatch()
		log := observability.FromGin(c)

		body, err := httpbody.Read(c.Request.Context(), c.Request.Body)
		if err != nil {
			log.Debug("Failed to read request body", "err", err)
			writeOpenAIError(c, http.StatusBadRequest, "invalid_request_error", "Failed to read request body.")
			return
		}
		if len(body) > requestcontext.MaxRequestBodyBytes {
			writeOpenAIError(c, http.StatusRequestEntityTooLarge, "invalid_request_error", "Request body too large.")
			return
		}
		observability.LogServerProxyRequestShape(c, body)
		defer observability.RecordServerProxyResponseID(c)()

		ctx := requestcontext.WithClientIdentity(c.Request.Context(), requestcontext.ChatClientIdentity(c.Request.Header, body))
		ctx = auth.ResolveUserFromContext(ctx, authSvc, middleware.InstallationFrom(c), middleware.APIKeyFrom(c), requestcontext.CallerFrom(ctx))
		ctx, err = auth.ResolveRoutingAssignment(ctx, authSvc, middleware.InstallationFrom(c), requestcontext.CallerFrom(ctx))
		if err != nil {
			log.Error("Failed to resolve routing assignment", "installation_id", middleware.InstallationFrom(c).ID, "err", err)
			c.Header("Retry-After", "1")
			writeOpenAIError(c, http.StatusServiceUnavailable, "api_error", "Routing policy temporarily unavailable.")
			return
		}
		c.Request = c.Request.WithContext(ctx)

		if err := svc.ProxyOpenAIChatCompletion(c.Request.Context(), body, c.Writer, c.Request); err != nil {
			cls, ok := vocab.Classify(err)
			if ok && cls.Kind == ingress.DispatchErrorUpstreamStatus {
				if c.Writer.Written() {
					return
				}
				writeOpenAIError(c, cls.Status, "api_error", cls.Message)
				return
			}
			if c.Writer.Written() {
				log.Error("Proxy failed mid-stream", "err", logsafe.Error(err))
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
			log.Error("Proxy failed", "err", logsafe.Error(err))
			writeOpenAIError(c, http.StatusBadGateway, "api_error", vocab.TerminalMessage(err))
			return
		}
	}
}

func openAIErrorType(cls ingress.DispatchErrorClass) string {
	if cls.Refusal != nil {
		return cls.Refusal.OpenAIType()
	}
	if cls.Kind.IsClientError() {
		return "invalid_request_error"
	}
	return "api_error"
}

func writeOpenAIError(c *gin.Context, status int, errType, message string) {
	writeOpenAIErrorWithCode(c, status, errType, message, "")
}

func writeOpenAIErrorWithCode(c *gin.Context, status int, errType, message, code string) {
	var codeValue any
	if code != "" {
		codeValue = code
	}
	c.AbortWithStatusJSON(status, gin.H{
		"error": gin.H{
			"message": message,
			"type":    errType,
			"param":   nil,
			"code":    codeValue,
		},
	})
}
