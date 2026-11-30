package google_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/google"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"
)

func TestNativeClientServesCloudCodeSubscriptionTurnsOnCloudCode(t *testing.T) {
	var gotPath, gotAuthorization, gotAPIKey string
	var gotBody []byte
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuthorization, gotAPIKey = r.URL.RequestURI(), r.Header.Get("Authorization"), r.Header.Get("x-goog-api-key")
		gotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"hi\"}]}}]},\"traceId\":\"t\"}\r\n\r\n")
	}))
	defer upstream.Close()

	client := google.NewNativeClient("deployment-key", "http://unused.invalid").WithCloudCodeBaseURL(upstream.URL)
	ctx := requestcontext.WithCredentials(context.Background(), &requestcontext.Credentials{APIKey: []byte("google-oauth-token"), Source: requestcontext.SourceGoogleSubscription, OAuth: true})
	prep := providers.PreparedRequest{
		Body:    []byte(`{"contents":[{"role":"user","parts":[{"text":"hi"}]}],"generationConfig":{"thinkingConfig":{"thinkingLevel":"LOW"}}}`),
		Headers: http.Header{translate.GeminiStreamHintHeader: []string{"true"}},
	}
	inbound := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1beta/models/gemini-3.8-flash:streamGenerateContent", nil)
	inbound.Header.Set(requestcontext.CloudCodeProjectHeader, "project-1")
	recorder := httptest.NewRecorder()

	require.NoError(t, client.Proxy(ctx, router.Decision{Provider: providers.ProviderGoogle, Model: "gemini-3.8-flash"}, prep, recorder, inbound))

	assert.Equal(t, "/v1internal:streamGenerateContent?alt=sse", gotPath)
	assert.Equal(t, "Bearer google-oauth-token", gotAuthorization)
	assert.Empty(t, gotAPIKey, "the deployment Gemini key must not reach Cloud Code")
	assert.Equal(t, "project-1", gjson.GetBytes(gotBody, "project").String())
	assert.Equal(t, "gemini-3.8-flash-low", gjson.GetBytes(gotBody, "model").String())
	assert.JSONEq(t, string(prep.Body), gjson.GetBytes(gotBody, "request").Raw)
	assert.Equal(t, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"hi\"}]}}]}\r\n\r\n", recorder.Body.String())
	assert.Equal(t, "true", prep.Headers.Get(translate.GeminiStreamHintHeader), "a retry of the same prepared request must still stream")
}

func TestNativeClientKeepsAPIKeyTurnsOnGenerativeLanguage(t *testing.T) {
	var gotPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_, _ = io.WriteString(w, `{}`)
	}))
	defer upstream.Close()

	client := google.NewNativeClient("deployment-key", upstream.URL).WithCloudCodeBaseURL("http://unused.invalid")
	prep := providers.PreparedRequest{Body: []byte(`{"contents":[]}`), Headers: make(http.Header)}
	inbound := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", strings.NewReader(""))

	require.NoError(t, client.Proxy(t.Context(), router.Decision{Model: "gemini-3.8-flash"}, prep, httptest.NewRecorder(), inbound))
	assert.Equal(t, "/v1beta/models/gemini-3.8-flash:generateContent", gotPath)
}
