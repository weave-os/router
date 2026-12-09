package openai_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/api/openai"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/translate"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/tidwall/gjson"
)

var validationVocab = ingress.ErrorVocabulary{Classify: proxy.ClassifyDispatchError, TerminalMessage: proxy.TerminalErrorMessage}

type openAIValidationService struct {
	bodies []string
}

func (svc *openAIValidationService) ProxyOpenAIChatCompletion(_ context.Context, body []byte, writer http.ResponseWriter, _ *http.Request) error {
	return svc.accept(body, writer)
}

func (svc *openAIValidationService) ProxyOpenAIResponses(_ context.Context, body []byte, writer http.ResponseWriter, _ *http.Request) error {
	if gjson.GetBytes(body, "messages").Exists() {
		svc.bodies = append(svc.bodies, string(body))
		_, err := translate.ConvertResponsesToChatCompletions(body)
		return err
	}
	return svc.accept(body, writer)
}

func (svc *openAIValidationService) accept(body []byte, writer http.ResponseWriter) error {
	svc.bodies = append(svc.bodies, string(body))
	writer.WriteHeader(http.StatusOK)
	return nil
}

func TestChatCompletionHandlerValidation(t *testing.T) {
	const path = "/v1/chat/completions"
	svc := &openAIValidationService{}
	handler := openai.ChatCompletionHandler(svc, nil, validationVocab)
	invalid := []string{`{}`, `{"messages":null}`, `{"messages":[]}`, `{"messages":{}}`}
	const prefix = `{"messages":[{"role":"user","content":"hi"}],`
	for _, field := range []string{"max_tokens", "max_completion_tokens"} {
		invalid = append(invalid, invalidTokenBodies(prefix, field)...)
	}
	invalid = append(invalid, prefix+`"max_tokens":5,"max_completion_tokens":0}`)
	assertOpenAIValidationRejections(t, path, handler, svc, invalid)

	body := prefix + `"max_tokens":10000000}`
	svc.bodies = nil
	rec := serveOpenAIValidation(t, path, handler, body)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, []string{body}, svc.bodies)
}

func invalidTokenBodies(prefix, field string) []string {
	var invalid []string
	for _, limit := range []string{`-1`, `0`, `"abc"`, `1.5`, `true`, `1e30`} {
		invalid = append(invalid, fmt.Sprintf(`%s%q:%s}`, prefix, field, limit))
	}
	return invalid
}

func assertOpenAIValidationRejections(t *testing.T, path string, handler gin.HandlerFunc, svc *openAIValidationService, invalid []string) {
	t.Helper()
	for _, body := range append([]string{`[]`, `"x"`, `{bad`, ``, `null`}, invalid...) {
		t.Run(fmt.Sprintf("reject %q", body), func(t *testing.T) {
			const preFixStatusWithFake = http.StatusOK
			svc.bodies = nil
			rec := serveOpenAIValidation(t, path, handler, body)
			assert.Equal(t, http.StatusBadRequest, rec.Code, "pre-fix status with fake: %d", preFixStatusWithFake)
			assert.Equal(t, "invalid_request_error", gjson.GetBytes(rec.Body.Bytes(), "error.type").String())
			assert.Empty(t, svc.bodies)
		})
	}
}

func serveOpenAIValidation(t *testing.T, path string, handler gin.HandlerFunc, body string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.POST(path, handler)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(body)))
	return rec
}
