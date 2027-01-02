package gemini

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
	"github.com/tidwall/gjson"

	"weave-os/router/internal/ingress"
)

func TestSplitModelAction(t *testing.T) {
	cases := []struct {
		name       string
		in         string
		wantModel  string
		wantStream bool
		wantOK     bool
	}{
		{
			name:      "generate content",
			in:        "gemini-1.5-pro:generateContent",
			wantModel: "gemini-1.5-pro",
			wantOK:    true,
		},
		{
			name:       "stream generate content",
			in:         "gemini-1.5-pro:streamGenerateContent",
			wantModel:  "gemini-1.5-pro",
			wantStream: true,
			wantOK:     true,
		},
		{
			name:      "model with version segments",
			in:        "gemini-2.5-flash-lite:generateContent",
			wantModel: "gemini-2.5-flash-lite",
			wantOK:    true,
		},
		{
			name: "no action suffix",
			in:   "gemini-1.5-pro",
		},
		{
			name: "unknown action",
			in:   "gemini-1.5-pro:countTokens",
		},
		{
			name: "missing model name",
			in:   ":generateContent",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			model, stream, ok := splitModelAction(tc.in)
			assert.Equal(t, tc.wantOK, ok)
			if !ok {
				return
			}
			assert.Equal(t, tc.wantModel, model)
			assert.Equal(t, tc.wantStream, stream)
		})
	}
}

func TestInjectModelAndStream(t *testing.T) {
	body := []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)
	out, err := injectModelAndStream(body, "gemini-1.5-pro", true)
	require.NoError(t, err)
	assert.Contains(t, string(out), `"model":"gemini-1.5-pro"`)
	assert.Contains(t, string(out), `"stream":true`)
}

func TestInjectModelAndStreamRejectsBodiesThatAreNotAJSONObject(t *testing.T) {
	const model = "gemini-2.5-flash"
	deep := `{"contents":` + strings.Repeat("[", 300) + `1` + strings.Repeat("]", 300) + `}`
	for _, body := range []string{
		`{"contents":`,
		`[]`,
		`"contents"`,
		``,
		deep,
		`{"contents":[],"contents":[]}`,
		`{"model":"a","\u006dodel":"b"}`,
	} {
		_, err := injectModelAndStream([]byte(body), model, false)
		assert.Error(t, err, "body %q", body)
	}
}

type failingGeminiProxy struct{ err error }

func (f failingGeminiProxy) ProxyGeminiGenerateContent(_ context.Context, _ []byte, _ http.ResponseWriter, _ *http.Request) error {
	return f.err
}

func TestGenerateContentHandler_MapsDispatchErrorStatusForClientAndUnavailableErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)
	sentinel := errors.New("synthetic dispatch error")

	cases := []struct {
		name       string
		cls        ingress.DispatchErrorClass
		wantStatus string
	}{
		{
			name:       "image_limit_exceeded",
			cls:        ingress.DispatchErrorClass{Kind: ingress.DispatchErrorImageLimitExceeded, Status: http.StatusBadRequest, Message: "too many images"},
			wantStatus: "INVALID_ARGUMENT",
		},
		{
			name:       "no_routable_models",
			cls:        ingress.DispatchErrorClass{Kind: ingress.DispatchErrorNoRoutableModels, Status: http.StatusBadRequest, Message: "no routable model"},
			wantStatus: "INVALID_ARGUMENT",
		},
		{
			name:       "allowlist_empties_pool",
			cls:        ingress.DispatchErrorClass{Kind: ingress.DispatchErrorAllowlistEmptiesPool, Status: http.StatusBadRequest, Message: "allowlist empty"},
			wantStatus: "INVALID_ARGUMENT",
		},
		{
			name:       "translation_provider_unavailable",
			cls:        ingress.DispatchErrorClass{Kind: ingress.DispatchErrorTranslationProviderUnavailable, Status: http.StatusServiceUnavailable, RetryAfter: true, Message: "no compatible provider"},
			wantStatus: "UNAVAILABLE",
		},
		{
			name:       "classifier_unavailable",
			cls:        ingress.DispatchErrorClass{Kind: ingress.DispatchErrorClassifierUnavailable, Status: http.StatusServiceUnavailable, RetryAfter: true, Message: "classifier unavailable"},
			wantStatus: "UNAVAILABLE",
		},
		{
			name:       "subscription_pool_throttled",
			cls:        ingress.DispatchErrorClass{Kind: ingress.DispatchErrorSubscriptionPoolThrottled, Status: http.StatusTooManyRequests, RetryAfter: true, Message: "throttled"},
			wantStatus: "RESOURCE_EXHAUSTED",
		},
		{
			name:       "no_eligible_provider_keeps_failed_precondition",
			cls:        ingress.DispatchErrorClass{Kind: ingress.DispatchErrorNoEligibleProvider, Status: http.StatusBadRequest, Message: "no eligible provider"},
			wantStatus: "FAILED_PRECONDITION",
		},
		{
			name:       "not_implemented_keeps_unimplemented",
			cls:        ingress.DispatchErrorClass{Kind: ingress.DispatchErrorNotImplemented, Status: http.StatusNotImplemented, Message: "not implemented"},
			wantStatus: "UNIMPLEMENTED",
		},
		{
			name:       "routed_model_incompatible_keeps_upstream_error",
			cls:        ingress.DispatchErrorClass{Kind: ingress.DispatchErrorRoutedModelIncompatible, Status: http.StatusBadGateway, Message: "incompatible"},
			wantStatus: "UPSTREAM_ERROR",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			vocab := ingress.ErrorVocabulary{
				Classify: func(err error) (ingress.DispatchErrorClass, bool) {
					if errors.Is(err, sentinel) {
						return tc.cls, true
					}
					return ingress.DispatchErrorClass{}, false
				},
				TerminalMessage: func(error) string { return "upstream failed" },
			}
			engine := gin.New()
			engine.POST("/v1beta/models/:modelAction", GenerateContentHandler(failingGeminiProxy{err: sentinel}, nil, vocab))

			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-flash:generateContent", strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`))
			engine.ServeHTTP(rec, req)

			assert.Equal(t, tc.cls.Status, rec.Code)
			assert.Equal(t, tc.wantStatus, gjson.GetBytes(rec.Body.Bytes(), "error.status").Str)
			assert.Equal(t, tc.cls.Message, gjson.GetBytes(rec.Body.Bytes(), "error.message").Str)
		})
	}
}
