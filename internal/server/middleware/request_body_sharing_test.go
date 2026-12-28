package middleware_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	openaiapi "weave-os/router/internal/api/openai"
	"weave-os/router/internal/ingress"
	"weave-os/router/internal/router"
	"weave-os/router/internal/server/middleware"
)

type admitAnyThread struct{}

func (admitAnyThread) AdmitClassifierThread(ctx context.Context, _ string) (context.Context, error) {
	return ctx, nil
}

type recordingResponses struct{ body []byte }

func (r *recordingResponses) ProxyOpenAIResponses(_ context.Context, body []byte, _ http.ResponseWriter, _ *http.Request) error {
	r.body = body
	return nil
}

func TestHandlerReusesTheBodyTheMiddlewareRead(t *testing.T) {
	gin.SetMode(gin.TestMode)
	responses := &recordingResponses{}
	engine := gin.New()
	engine.POST("/v1/responses",
		middleware.WithClassifierThread(admitAnyThread{}, func(router.Strategy) bool { return true }),
		openaiapi.ResponsesHandler(responses, nil, ingress.ErrorVocabulary{}))
	body := []byte(`{"model":"gpt-5.5","input":"` + strings.Repeat("x", 4<<20) + `"}`)
	allocated := func(run func()) uint64 {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		run()
		runtime.ReadMemStats(&after)
		return after.TotalAlloc - before.TotalAlloc
	}
	readOnce := allocated(func() {
		_, err := io.ReadAll(bytes.NewReader(body))
		require.NoError(t, err)
	})

	served := allocated(func() {
		engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", bytes.NewReader(body)))
	})

	require.True(t, bytes.Equal(body, responses.body), "the handler must see the bytes the client sent")
	assert.Less(t, served, readOnce+readOnce/2, "the body is read off the connection once")
}
