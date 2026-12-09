package anthropic_test

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/api/anthropic"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/observability"
	"weave-os/router/internal/proxy"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/tidwall/gjson"
)

type messagesValidationService struct {
	bodies []string
}

func (svc *messagesValidationService) ProxyMessages(_ context.Context, body []byte, writer http.ResponseWriter, _ *http.Request) error {
	svc.bodies = append(svc.bodies, string(body))
	writer.WriteHeader(http.StatusOK)
	return nil
}

const validValidationMessages = `{"messages":[{"role":"user","content":"synthetic-body-marker"}]}`

func TestMessagesHandlerValidation(t *testing.T) {
	invalid := []string{`[]`, `"x"`, `{bad`, ``, `null`, `{}`, `{"messages":null}`, `{"messages":[]}`, `{"messages":{}}`}
	for _, limit := range []string{`-1`, `0`, `"abc"`, `1.5`, `true`, `1e30`} {
		invalid = append(invalid, messagesWithLimit(limit))
	}
	for _, body := range invalid {
		t.Run(fmt.Sprintf("reject %q", body), func(t *testing.T) {
			const preFixStatusWithFake = http.StatusOK
			rec, svc := serveMessagesValidation(t, "/v1/messages", body, nil)
			assert.Equal(t, http.StatusBadRequest, rec.Code, "pre-fix status with fake: %d", preFixStatusWithFake)
			assert.Equal(t, "invalid_request_error", gjson.GetBytes(rec.Body.Bytes(), "error.type").String())
			assert.Empty(t, svc.bodies)
		})
	}
	for _, body := range []string{validValidationMessages, messagesWithLimit(`10000000`)} {
		rec, svc := serveMessagesValidation(t, "/v1/messages", body, nil)
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, []string{body}, svc.bodies)
	}
}

func TestMessagesValidationLogOmitsBody(t *testing.T) {
	var logs bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	rec, svc := serveMessagesValidation(t, "/v1/messages", messagesWithLimit(`"synthetic-bad-limit"`), log)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Empty(t, svc.bodies)
	assert.Contains(t, logs.String(), `"field":"max_tokens"`)
	assert.Contains(t, logs.String(), `"reason":`)
	assert.NotContains(t, logs.String(), "synthetic-body-marker")
	assert.NotContains(t, logs.String(), "synthetic-bad-limit")
}

func TestPrepareHandoffHandlerValidation(t *testing.T) {
	const path = "/v1/route/handoff"
	rec, svc := serveMessagesValidation(t, path, validValidationMessages, nil)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, []string{validValidationMessages}, svc.bodies)

	rec, svc = serveMessagesValidation(t, path, `{"messages":[]}`, nil)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, "invalid_request_error", gjson.GetBytes(rec.Body.Bytes(), "error.type").String())
	assert.Empty(t, svc.bodies)
}

func messagesWithLimit(limit string) string {
	return strings.TrimSuffix(validValidationMessages, "}") + `,"max_tokens":` + limit + `}`
}

func serveMessagesValidation(t *testing.T, path, body string, log *slog.Logger) (*httptest.ResponseRecorder, *messagesValidationService) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	svc := &messagesValidationService{}
	vocab := ingress.ErrorVocabulary{Classify: proxy.ClassifyDispatchError, TerminalMessage: proxy.TerminalErrorMessage}
	handler := anthropic.MessagesHandler(svc, nil, vocab)
	if path == "/v1/route/handoff" {
		handler = anthropic.PrepareHandoffHandler(svc, nil, vocab)
	}
	engine := gin.New()
	engine.POST(path, handler)
	ctx := t.Context()
	if log != nil {
		ctx = observability.WithLogger(ctx, log)
	}
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodPost, path, strings.NewReader(body)))
	return rec, svc
}
