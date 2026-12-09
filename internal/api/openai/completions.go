package openai

import (
	"context"
	"io"
	"log/slog"
	"net/http"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/server/middleware"

	"github.com/gin-gonic/gin"
)

type ChatCompletions interface {
	ProxyOpenAIChatCompletion(ctx context.Context, body []byte, w http.ResponseWriter, r *http.Request) error
}

func ChatCompletionHandler(svc ChatCompletions, authSvc *auth.Service, vocab ingress.ErrorVocabulary) gin.HandlerFunc {
	return func(c *gin.Context) {
		log := observability.FromGin(c)

		body, ok := readOpenAIRequestBody(c, log, vocab, ingress.ValidateChatCompletionsRequest)
		if !ok {
			return
		}
		observability.LogServerProxyRequestShape(c, body)
		defer observability.RecordServerProxyResponseID(c)()

		ctx := requestcontext.WithClientIdentity(c.Request.Context(), requestcontext.ChatClientIdentity(c.Request.Header, body))
		ctx = auth.ResolveUserFromContext(ctx, authSvc, middleware.InstallationFrom(c), middleware.APIKeyFrom(c), requestcontext.CallerFrom(ctx))
		ctx, err := auth.ResolveRoutingAssignment(ctx, authSvc, middleware.InstallationFrom(c), requestcontext.CallerFrom(ctx))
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

func readOpenAIRequestBody(c *gin.Context, log *slog.Logger, vocab ingress.ErrorVocabulary, validate func([]byte) error) ([]byte, bool) {
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, requestcontext.MaxRequestBodyBytes+1))
	if err != nil {
		log.Debug("Failed to read request body", "err", err)
		writeOpenAIError(c, http.StatusBadRequest, "invalid_request_error", "Failed to read request body.")
		return nil, false
	}
	if len(body) > requestcontext.MaxRequestBodyBytes {
		writeOpenAIError(c, http.StatusRequestEntityTooLarge, "invalid_request_error", "Request body too large.")
		return nil, false
	}
	if err := validate(body); err != nil {
		writeRequestValidationError(c, log, vocab, err)
		return nil, false
	}
	return body, true
}

func writeRequestValidationError(c *gin.Context, log *slog.Logger, vocab ingress.ErrorVocabulary, err error) {
	if cls, ok := vocab.Classify(err); ok {
		ingress.LogDispatchErrorClass(log, cls, err)
		writeOpenAIErrorWithCode(c, cls.Status, openAIErrorType(cls), cls.Message, ingress.OpenAIErrorCode(cls.Kind))
		return
	}
	writeOpenAIError(c, http.StatusBadRequest, "invalid_request_error", "Invalid request.")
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
