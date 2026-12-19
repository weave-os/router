package anthropic

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/conversation"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/observability/logsafe"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/server/middleware"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func PrepareHandoffHandler(svc MessagesProxy, authSvc *auth.Service, vocab ingress.ErrorVocabulary) gin.HandlerFunc {
	messages := MessagesHandler(svc, authSvc, vocab)
	return func(c *gin.Context) {
		c.Request = c.Request.WithContext(conversation.WithHandoffPreparation(c.Request.Context()))
		messages(c)
	}
}

var errRequestBodyTooLarge = errors.New("request body too large")

type MessagesProxy interface {
	ProxyMessages(ctx context.Context, body []byte, w http.ResponseWriter, r *http.Request) error
}

func MessagesHandler(svc MessagesProxy, authSvc *auth.Service, vocab ingress.ErrorVocabulary) gin.HandlerFunc {
	return func(c *gin.Context) {
		log := observability.FromGin(c)

		body, err := readMessagesBody(c, log)
		if err != nil {
			return
		}
		if name, invalid := toolMissingInputSchema(body); invalid {
			writeAnthropicError(c, http.StatusBadRequest, "invalid_request_error", missingInputSchemaMessage(name))
			return
		}

		msgs := gjson.GetBytes(body, "messages")
		log.Debug("inbound anthropic request",
			"body_bytes", len(body),
			"message_count", int(msgs.Get("#").Int()),
			"system_chars", len(gjson.GetBytes(body, "system").String()),
			"model", gjson.GetBytes(body, "model").String(),
			"max_tokens", gjson.GetBytes(body, "max_tokens").Int(),
			"session_id", c.Request.Header.Get("X-Claude-Code-Session-Id"),
		)

		ctx := stashClientIdentity(c.Request.Context(), c.Request.Header, body)
		if _, agentShadow := requestcontext.AgentShadowEvalFromContext(ctx); !agentShadow {
			ctx = auth.ResolveUserFromContext(ctx, authSvc, middleware.InstallationFrom(c), middleware.APIKeyFrom(c), requestcontext.CallerFrom(ctx))
			ctx, err = auth.ResolveRoutingAssignment(ctx, authSvc, middleware.InstallationFrom(c), requestcontext.CallerFrom(ctx))
			if err != nil {
				log.Error("Failed to resolve routing assignment", "installation_id", middleware.InstallationFrom(c).ID, "err", err)
				c.Header("Retry-After", "1")
				writeAnthropicError(c, http.StatusServiceUnavailable, "api_error", "Routing policy temporarily unavailable.")
				return
			}
		}
		c.Request = c.Request.WithContext(ctx)

		if err := svc.ProxyMessages(c.Request.Context(), body, c.Writer, c.Request); err != nil {
			cls, ok := vocab.Classify(err)
			if ok && cls.Kind == ingress.DispatchErrorUpstreamStatus {
				if c.Writer.Written() {
					return
				}
				writeAnthropicError(c, cls.Status, "api_error", cls.Message)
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
				writeAnthropicError(c, cls.Status, anthropicErrorType(cls), cls.Message)
				return
			}
			log.Error("Proxy failed", "err", logsafe.Error(err))
			writeAnthropicError(c, http.StatusBadGateway, "api_error", vocab.TerminalMessage(err))
			return
		}
	}
}

func readMessagesBody(c *gin.Context, log *slog.Logger) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, requestcontext.MaxRequestBodyBytes+1))
	if err != nil {
		log.Debug("Failed to read request body", "err", err)
		writeAnthropicError(c, http.StatusBadRequest, "invalid_request_error", "Failed to read request body.")
		return nil, err
	}
	if len(body) > requestcontext.MaxRequestBodyBytes {
		logOversizeBody(log, c.Request)
		writeAnthropicError(c, http.StatusRequestEntityTooLarge, "invalid_request_error", "Request body too large.")
		return nil, errRequestBodyTooLarge
	}
	body, err = withoutUpstreamGatewayEndUser(c.Request.Context(), body)
	if err != nil {
		log.Warn("Failed to strip end-user metadata from gateway request", "err", err)
		writeAnthropicError(c, http.StatusBadRequest, "invalid_request_error", "Request body must be a JSON object.")
		return nil, err
	}
	return body, nil
}

func withoutUpstreamGatewayEndUser(ctx context.Context, body []byte) ([]byte, error) {
	if _, isUpstreamGateway := requestcontext.UpstreamGatewayFrom(ctx); !isUpstreamGateway {
		return body, nil
	}
	return sjson.DeleteBytes(body, "metadata.user_id")
}

func stashClientIdentity(ctx context.Context, h http.Header, body []byte) context.Context {
	metaRaw := gjson.GetBytes(body, "metadata.user_id").String()
	meta := requestcontext.ParseClaudeCodeMetadata(metaRaw)

	id := requestcontext.ClientIdentityFromHeaders(h)
	id.DeviceID = requestcontext.NormalizeClientIdentifier(meta.DeviceID)
	id.AccountID = requestcontext.NormalizeClientIdentifier(meta.AccountID)
	id.SessionID = requestcontext.AnthropicClientSessionID(h, meta)
	if metaEmail := requestcontext.NormalizeEmail(meta.Email); metaEmail != "" {
		id.Email = metaEmail
	}
	observability.FromContext(ctx).Debug("anthropic stashClientIdentity",
		"meta_raw_len", len(metaRaw),
		"parsed_email_present", meta.Email != "",
		"parsed_account_present", meta.AccountID != "",
		"parsed_device_present", meta.DeviceID != "",
		"parsed_account_len", len(meta.AccountID),
		"final_email_present", id.Email != "",
		"final_account_present", id.AccountID != "",
		"final_name_present", id.DisplayName != "",
		"header_email_present", h.Get("X-Weave-User-Email") != "",
		"header_name_present", h.Get("X-Weave-User-Name") != "",
	)
	return requestcontext.WithClientIdentity(ctx, id)
}

func anthropicErrorType(cls ingress.DispatchErrorClass) string {
	if cls.Refusal != nil {
		return cls.Refusal.AnthropicType()
	}
	if cls.Kind.IsClientError() {
		return "invalid_request_error"
	}
	return "api_error"
}

func logOversizeBody(log *slog.Logger, r *http.Request) {
	log.Warn("Request body too large",
		"content_length", r.ContentLength,
		"max_body_bytes", requestcontext.MaxRequestBodyBytes,
		"client_session_id", r.Header.Get("X-Claude-Code-Session-Id"),
		"user_agent", r.UserAgent(),
	)
}

func toolMissingInputSchema(body []byte) (string, bool) {
	tools := gjson.GetBytes(body, "tools")
	if !tools.IsArray() {
		return "", false
	}
	missing := ""
	tools.ForEach(func(_, tool gjson.Result) bool {
		if !toolTypeNeedsInputSchema(tool.Get("type").String()) {
			return true
		}
		if tool.Get("input_schema").IsObject() {
			return true
		}
		missing = tool.Get("name").String()
		if missing == "" {
			missing = "(unnamed)"
		}
		return false
	})
	return missing, missing != ""
}

func missingInputSchemaMessage(name string) string {
	return "tool " + name + " is missing input_schema"
}

func toolTypeNeedsInputSchema(toolType string) bool {
	return toolType == "" || toolType == "custom"
}

func writeAnthropicError(c *gin.Context, status int, errType, message string) {
	c.AbortWithStatusJSON(status, gin.H{
		"type": "error",
		"error": gin.H{
			"type":    errType,
			"message": message,
		},
	})
}
