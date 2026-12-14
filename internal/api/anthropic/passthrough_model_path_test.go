package anthropic_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	anthropicapi "weave-os/router/internal/api/anthropic"
	"weave-os/router/internal/ingress"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recordingPassthrough struct {
	called bool
	path   string
}

func (r *recordingPassthrough) PassthroughToProvider(_ context.Context, _ []byte, w http.ResponseWriter, req *http.Request) error {
	r.called = true
	r.path = req.URL.Path
	w.Header().Set("content-type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"id":"ok"}`))
	return nil
}

func newModelLookupEngine(svc anthropicapi.Passthrough) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.UseRawPath = true
	engine.UnescapePathValues = true
	handler := anthropicapi.PassthroughHandler(svc, ingress.ErrorVocabulary{})
	engine.GET("/v1/models", handler)
	engine.GET("/v1/models/:model", handler)
	return engine
}

func TestPassthroughHandler_ModelLookupRejectsIDsThatEscapeTheModelsPath(t *testing.T) {
	targets := []string{
		"/v1/models/..%2F..%2Fv1%2Fmessages%2Fbatches",
		"/v1/models/%3Flimit=1000",
		"/v1/models/..",
		"/v1/models/claude-sonnet-4-6..",
		"/v1/models/claude%5Csonnet",
		"/v1/models/claude%252Fsonnet",
		"/v1/models/claude%23frag",
	}

	for _, target := range targets {
		t.Run(target, func(t *testing.T) {
			svc := &recordingPassthrough{}
			engine := newModelLookupEngine(svc)
			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil)

			engine.ServeHTTP(rec, req)

			assert.False(t, svc.called, "malformed model path must not reach passthrough service")
			assert.Equal(t, http.StatusNotFound, rec.Code)
			assert.Contains(t, rec.Body.String(), "not_found_error")
		})
	}
}

func TestPassthroughHandler_ModelLookupForwardsModelIDs(t *testing.T) {
	targets := []string{
		"/v1/models",
		"/v1/models/claude-sonnet-4-6",
		"/v1/models/claude-3-5-sonnet-20241022",
		"/v1/models/claude-opus-4.5",
		"/v1/models/anthropic.claude-3-5-sonnet-20241022-v2:0",
		"/v1/models/claude-sonnet-4-5@20250929",
	}

	for _, target := range targets {
		t.Run(target, func(t *testing.T) {
			svc := &recordingPassthrough{}
			engine := newModelLookupEngine(svc)
			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil)

			engine.ServeHTTP(rec, req)

			require.True(t, svc.called, "valid model lookup must reach passthrough service")
			assert.Equal(t, http.StatusOK, rec.Code)
			assert.Equal(t, target, svc.path)
		})
	}
}
