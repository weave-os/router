package anthropic_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	anthropicapi "weave-os/router/internal/api/anthropic"
	"weave-os/router/internal/router"
)

type fakeRouteUsageRecorder struct {
	token   string
	report  router.RouteUsageReport
	applied bool
	err     error
}

func (f *fakeRouteUsageRecorder) RecordRouteUsage(_ context.Context, token string, report router.RouteUsageReport) (bool, error) {
	f.token, f.report = token, report
	return f.applied, f.err
}

func postRouteUsage(t *testing.T, recorder *fakeRouteUsageRecorder, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.POST("/v1/route/usage", anthropicapi.RouteUsageHandler(recorder))
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/route/usage", strings.NewReader(body))
	if token != "" {
		req.Header.Set(anthropicapi.HeaderRouteToken, token)
	}
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	return rec
}

func TestRouteUsageHandler_ForwardsAnAnthropicResponseUnmapped(t *testing.T) {
	recorder := &fakeRouteUsageRecorder{applied: true}
	body := `{"id":"msg_1","type":"message","model":"claude-sonnet-5-5","content":[],"stop_reason":"max_tokens","usage":{"input_tokens":12,"cache_read_input_tokens":900,"cache_creation_input_tokens":30,"output_tokens":45,"service_tier":"standard","inference_geo":"us","cache_creation":{"ephemeral_5m_input_tokens":10,"ephemeral_1h_input_tokens":20}}}`

	rec := postRouteUsage(t, recorder, "signed-token", body)

	require.Equal(t, http.StatusAccepted, rec.Code)
	assert.JSONEq(t, `{"applied":true}`, rec.Body.String())
	assert.Equal(t, "signed-token", recorder.token)
	assert.Equal(t, router.RouteUsageReport{
		Model:                      "claude-sonnet-5-5",
		StopReason:                 "max_tokens",
		OutputLimitReached:         true,
		InputTokens:                12,
		CacheReadInputTokens:       900,
		CacheCreationInputTokens:   30,
		CacheCreation1hInputTokens: 20,
		OutputTokens:               45,
		InferenceGeo:               "us",
	}, recorder.report)
}

func TestRouteUsageHandler_NormalizesUnavailableInferenceGeo(t *testing.T) {
	recorder := &fakeRouteUsageRecorder{applied: true}
	body := `{"model":"claude-sonnet-5-5","stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":5,"inference_geo":"not_available"}}`

	rec := postRouteUsage(t, recorder, "signed-token", body)

	require.Equal(t, http.StatusAccepted, rec.Code)
	assert.Empty(t, recorder.report.InferenceGeo)
}

func TestRouteUsageHandler_ReadsServedBy(t *testing.T) {
	for name, tc := range map[string]struct{ servedBy, want string }{
		"string":     {servedBy: `" anthropic_gateway "`, want: "anthropic_gateway"},
		"not string": {servedBy: `7`, want: ""},
		"null":       {servedBy: `null`, want: ""},
	} {
		t.Run(name, func(t *testing.T) {
			recorder := &fakeRouteUsageRecorder{applied: true}
			body := `{"model":"claude-sonnet-5-5","served_by":` + tc.servedBy + `,"usage":{"input_tokens":10,"output_tokens":5}}`

			rec := postRouteUsage(t, recorder, "signed-token", body)

			require.Equal(t, http.StatusAccepted, rec.Code)
			assert.Equal(t, tc.want, recorder.report.ServedBy)
		})
	}
}

func TestRouteUsageHandler_Errors(t *testing.T) {
	valid := `{"model":"claude-sonnet-5-5","usage":{"input_tokens":1}}`
	cases := []struct {
		name, token, body, want string
		err                     error
		status                  int
	}{
		{name: "missing token", body: valid, status: http.StatusBadRequest, want: `{"error":{"code":"invalid_request","message":"Request must include the x-weave-route-token header."}}`},
		{name: "not an object", token: "t", body: `[]`, status: http.StatusBadRequest, want: `{"error":{"code":"invalid_request","message":"Request body must be a JSON object."}}`},
		{name: "missing model", token: "t", body: `{"usage":{}}`, status: http.StatusBadRequest, want: `{"error":{"code":"invalid_request","message":"Request body must include model."}}`},
		{name: "missing usage", token: "t", body: `{"model":"m"}`, status: http.StatusBadRequest, want: `{"error":{"code":"invalid_request","message":"Request body must include a usage object."}}`},
		{name: "negative count", token: "t", body: `{"model":"m","usage":{"output_tokens":-1}}`, status: http.StatusBadRequest, want: `{"error":{"code":"invalid_request","message":"usage.output_tokens must be a non-negative integer."}}`},
		{name: "expired or foreign token", token: "t", body: valid, err: router.ErrRouteUsageTokenInvalid, status: http.StatusNotFound, want: `{"error":{"code":"route_not_found","message":"Route token is expired, invalid, or was issued to another installation."}}`},
		{name: "history store unavailable", token: "t", body: valid, err: errors.New("store down"), status: http.StatusServiceUnavailable, want: `{"error":{"code":"unavailable","message":"Route usage could not be recorded. Retry later."}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := postRouteUsage(t, &fakeRouteUsageRecorder{err: tc.err}, tc.token, tc.body)

			assert.Equal(t, tc.status, rec.Code)
			assert.JSONEq(t, tc.want, rec.Body.String())
		})
	}
}
