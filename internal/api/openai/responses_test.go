package openai_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/api/openai"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/proxy"
	"weave-os/router/internal/requestcontext"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type identityCapturingResponses struct {
	identity requestcontext.ClientIdentity
}

func (r *identityCapturingResponses) ProxyOpenAIResponses(ctx context.Context, _ []byte, w http.ResponseWriter, _ *http.Request) error {
	r.identity = requestcontext.ClientIdentityFrom(ctx)
	w.WriteHeader(http.StatusOK)
	return nil
}

func TestResponsesHandlerRecordsCodexInstallationIDAsDeviceID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const installationID = "11111111-2222-4333-8444-555555555555"
	for name, tc := range map[string]struct {
		header string
		body   string
	}{
		"header":          {header: installationID, body: `{"model":"gpt-5","input":"hi"}`},
		"client metadata": {body: `{"model":"gpt-5","input":"hi","client_metadata":{"x-codex-installation-id":"` + installationID + `"}}`},
	} {
		t.Run(name, func(t *testing.T) {
			svc := &identityCapturingResponses{}
			engine := gin.New()
			engine.POST("/v1/responses", openai.ResponsesHandler(svc, nil, ingress.ErrorVocabulary{Classify: proxy.ClassifyDispatchError, TerminalMessage: proxy.TerminalErrorMessage}))
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", strings.NewReader(tc.body))
			if tc.header != "" {
				req.Header.Set("x-codex-installation-id", tc.header)
			}
			rec := httptest.NewRecorder()
			engine.ServeHTTP(rec, req)

			require.Equal(t, http.StatusOK, rec.Code)
			assert.Equal(t, installationID, svc.identity.DeviceID)
		})
	}
}
