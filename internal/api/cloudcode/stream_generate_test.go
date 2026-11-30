package cloudcode_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"weave-os/router/internal/api/cloudcode"
	"weave-os/router/internal/requestcontext"
)

func serveStreamGenerate(t *testing.T, body string, generate gin.HandlerFunc) *httptest.ResponseRecorder {
	t.Helper()
	engine := gin.New()
	engine.POST("/v1internal/rpc/streamGenerateContent", cloudcode.StreamGenerateHandler(generate))
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1internal/rpc/streamGenerateContent?alt=sse", strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer google-oauth-token")
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	return recorder
}

func TestStreamGenerateUnwrapsEnvelopeAndWrapsStreamedChunks(t *testing.T) {
	var gotBody, gotModelAction, gotAuthorization, gotCloudCodeAuthorization, gotProject, gotCloudCodeModel string
	recorder := serveStreamGenerate(t,
		`{"project":"p","requestId":"r","model":"gemini-3.8-flash-high","requestType":"agent","request":{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}}`,
		func(c *gin.Context) {
			raw, err := io.ReadAll(c.Request.Body)
			require.NoError(t, err)
			gotBody, gotModelAction, gotAuthorization = string(raw), c.Param("modelAction"), c.GetHeader("Authorization")
			gotCloudCodeAuthorization, gotProject, gotCloudCodeModel = c.GetHeader(requestcontext.CloudCodeAuthorizationHeader), c.GetHeader(requestcontext.CloudCodeProjectHeader), c.GetHeader(requestcontext.CloudCodeModelHeader)
			c.Header("Content-Type", "text/event-stream")
			c.Status(http.StatusOK)
			_, _ = c.Writer.WriteString("data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"he\"}]}}]}\r\n\r\ndata: {\"candidates\"")
			_, _ = c.Writer.WriteString(":[{\"finishReason\":\"STOP\"}]}\r\n\r\n")
		})

	assert.JSONEq(t, `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`, gotBody)
	assert.Equal(t, "gemini-3.8-flash-high:streamGenerateContent", gotModelAction)
	assert.Empty(t, gotAuthorization, "the Google sign-in token must not be read as a Gemini API key")
	assert.Equal(t, "Bearer google-oauth-token", gotCloudCodeAuthorization)
	assert.Equal(t, "p", gotProject)
	assert.Equal(t, "gemini-3.8-flash-high", gotCloudCodeModel)
	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t,
		"data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"he\"}]}}]}}\r\n\r\ndata: {\"response\":{\"candidates\":[{\"finishReason\":\"STOP\"}]}}\r\n\r\n",
		recorder.Body.String())
}

func TestStreamGenerateLeavesErrorsInGoogleShape(t *testing.T) {
	recorder := serveStreamGenerate(t, `{"model":"m","request":{}}`, func(c *gin.Context) {
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": 503, "status": "UNAVAILABLE", "message": "down"}})
	})

	assert.Equal(t, http.StatusServiceUnavailable, recorder.Code)
	assert.JSONEq(t, `{"error":{"code":503,"status":"UNAVAILABLE","message":"down"}}`, recorder.Body.String())
}

func TestStreamGenerateRejectsEnvelopeWithoutRequest(t *testing.T) {
	called := false
	recorder := serveStreamGenerate(t, `{"model":"m"}`, func(*gin.Context) { called = true })

	assert.False(t, called)
	assert.Equal(t, http.StatusBadRequest, recorder.Code)
}

func TestStreamGenerateDropsBufferedFragmentWhenTheTurnFails(t *testing.T) {
	recorder := serveStreamGenerate(t, `{"model":"m","request":{}}`, func(c *gin.Context) {
		_, _ = c.Writer.WriteString(`data: {"candidates"`)
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": 503, "status": "UNAVAILABLE", "message": "down"}})
	})

	assert.Equal(t, http.StatusServiceUnavailable, recorder.Code)
	assert.JSONEq(t, `{"error":{"code":503,"status":"UNAVAILABLE","message":"down"}}`, recorder.Body.String())
}
