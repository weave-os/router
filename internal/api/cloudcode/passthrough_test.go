package cloudcode_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"

	"weave-os/router/internal/api/cloudcode"
)

type recordingUpstream struct {
	path          string
	authorization string
}

func (u *recordingUpstream) Forward(_ http.ResponseWriter, r *http.Request, upstreamPath string) {
	u.path, u.authorization = upstreamPath, r.Header.Get("Authorization")
}

func TestPassthroughForwardsGoogleSignInButNeverTheRouterKey(t *testing.T) {
	for _, test := range []struct {
		name, routerKeyHeader, authorization, wantAuthorization string
	}{
		{name: "path key with Google sign-in", routerKeyHeader: "rk_path_key", authorization: "Bearer google-oauth-token", wantAuthorization: "Bearer google-oauth-token"},
		{name: "router key as bearer", authorization: "Bearer rk_bearer_key"},
	} {
		t.Run(test.name, func(t *testing.T) {
			upstream := &recordingUpstream{}
			engine := gin.New()
			engine.POST("/v1internal/rpc/:method", cloudcode.RPCPassthroughHandler(upstream))
			request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1internal/rpc/loadCodeAssist", nil)
			request.Header.Set("Authorization", test.authorization)
			if test.routerKeyHeader != "" {
				request.Header.Set("X-Weave-Router-Key", test.routerKeyHeader)
			}
			engine.ServeHTTP(httptest.NewRecorder(), request)

			assert.Equal(t, "/v1internal:loadCodeAssist", upstream.path)
			assert.Equal(t, test.wantAuthorization, upstream.authorization)
		})
	}
}

func TestPassthroughRejectsOperationsThatEscapeV1internal(t *testing.T) {
	for _, target := range []string{"/v1internal/a%2F..%2F..%2Fother", "/v1internal/..", "/v1internal/rpc/a%2F..%2Fother"} {
		t.Run(target, func(t *testing.T) {
			upstream := &recordingUpstream{}
			engine := gin.New()
			engine.UseRawPath, engine.UnescapePathValues = true, true
			engine.GET("/v1internal/:resource", cloudcode.ResourcePassthroughHandler(upstream))
			engine.POST("/v1internal/rpc/:method", cloudcode.RPCPassthroughHandler(upstream))
			method := http.MethodGet
			if strings.HasPrefix(target, "/v1internal/rpc/") {
				method = http.MethodPost
			}
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), method, target, nil))

			assert.Empty(t, upstream.path)
			assert.Equal(t, http.StatusNotFound, recorder.Code)
		})
	}
}
