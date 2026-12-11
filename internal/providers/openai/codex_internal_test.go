package openai

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func codexCtx(token, accountID string) context.Context {
	return context.WithValue(context.Background(), requestcontext.CredentialsContextKey{}, &requestcontext.Credentials{
		APIKey:    []byte(token),
		AccountID: []byte(accountID),
		Source:    "codex_subscription",
		OAuth:     true,
	})
}

func TestProxy_CodexOutOfRosterModelPreservesSelectedWireID(t *testing.T) {
	const model = "gpt-6-astra"
	var receivedModel string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveSyntheticCodexQuota(w, r) {
			return
		}
		assert.Equal(t, "/responses", r.URL.Path)
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		receivedModel = gjson.GetBytes(body, "model").String()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.completed\"}\\n\\n")
	}))
	defer upstream.Close()

	client := NewClient("deployment-key", "https://api.openai.example.invalid")
	client.SetCodexBaseURL(upstream.URL)
	prepared := providers.PreparedRequest{
		Body:     []byte(`{"model":"` + model + `","input":"hi","stream":true}`),
		Endpoint: providers.EndpointResponses,
		Headers:  make(http.Header),
	}
	err := client.Proxy(codexCtx("synthetic-codex-jwt", "synthetic-account"), router.Decision{
		Model: model, Provider: providers.ProviderOpenAI,
	}, prepared, httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", nil))
	require.NoError(t, err)
	assert.Equal(t, model, receivedModel)
}

func TestProxy_CodexLunaSubscriptionDispatch(t *testing.T) {
	const model = "gpt-6-luna"
	var receivedModel, receivedAccount, receivedAuth string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveSyntheticCodexQuota(w, r) {
			return
		}
		assert.Equal(t, "/responses", r.URL.Path)
		receivedAccount = r.Header.Get(requestcontext.ChatGPTAccountIDHeader)
		receivedAuth = r.Header.Get("Authorization")
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		receivedModel = gjson.GetBytes(body, "model").String()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.completed\"}\n\n")
	}))
	defer upstream.Close()

	client := NewClient("deployment-key", "https://api.openai.example.invalid")
	client.SetCodexBaseURL(upstream.URL)
	prepared := providers.PreparedRequest{
		Body:     []byte(`{"model":"` + model + `","input":"hi","stream":true}`),
		Endpoint: providers.EndpointResponses,
		Headers:  make(http.Header),
	}
	err := client.Proxy(codexCtx("synthetic-codex-jwt", "synthetic-account"), router.Decision{
		Model: model, Provider: providers.ProviderOpenAI,
	}, prepared, httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", nil))
	require.NoError(t, err)
	assert.Equal(t, model, receivedModel)
	assert.Equal(t, "synthetic-account", receivedAccount)
	assert.Equal(t, "Bearer synthetic-codex-jwt", receivedAuth)
}

// TestProxy_CodexSubscriptionDispatch verifies a Codex (ChatGPT) subscription
// credential reroutes the upstream call to the Codex backend's /responses
// endpoint with the required auth + account-id + beta + originator headers, and
// forwards the prepared Responses body byte-for-byte.
func TestProxy_CodexSubscriptionDispatch(t *testing.T) {
	var gotPath, gotAuth, gotAccount, gotBeta, gotOriginator string
	var gotBody []byte
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveSyntheticCodexQuota(w, r) {
			return
		}
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotAccount = r.Header.Get("ChatGPT-Account-ID")
		gotBeta = r.Header.Get("OpenAI-Beta")
		gotOriginator = r.Header.Get("originator")
		gotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "event: response.completed\ndata: {\"type\":\"response.completed\"}\n\n")
	}))
	defer upstream.Close()

	c := NewClient("deployment-key", upstream.URL)
	c.codexBaseURL = upstream.URL // point the Codex backend at the test server

	body := []byte(`{"model":"gpt-5.6-sol","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}],"store":false,"stream":true}`)
	prep := providers.PreparedRequest{Body: body, Endpoint: providers.EndpointResponses, Headers: make(http.Header)}
	rec := httptest.NewRecorder()
	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", strings.NewReader(""))

	ctx := codexCtx("eyJhbGciOiJ-codex-jwt", "acct-12345")
	err := c.Proxy(ctx, router.Decision{Model: "gpt-5.6-sol", Provider: providers.ProviderOpenAI}, prep, rec, clientReq)
	require.NoError(t, err)

	assert.Equal(t, "/responses", gotPath, "a Codex subscription turn must hit the Codex backend's /responses endpoint, not api.openai.com")
	assert.Equal(t, "Bearer eyJhbGciOiJ-codex-jwt", gotAuth, "the ChatGPT OAuth JWT must be sent as a Bearer token")
	assert.Equal(t, "acct-12345", gotAccount, "the ChatGPT-Account-ID header is required by the Codex backend")
	assert.Equal(t, "responses=experimental", gotBeta)
	assert.Equal(t, "codex_cli_rs", gotOriginator)
	assert.Empty(t, rec.Header().Get("x-api-key"))
	assert.Equal(t, body, gotBody, "the prepared Responses body must reach the Codex backend unchanged")
}

// TestProxy_CodexSubscriptionStripsUnsupportedParams verifies the params the
// ChatGPT backend 400s on ("Unsupported parameter: max_output_tokens") are
// dropped before dispatch, since a translated turn — Anthropic ingress always
// carries max_tokens — legitimately emits them.
func TestProxy_CodexSubscriptionStripsUnsupportedParams(t *testing.T) {
	var gotBody []byte
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveSyntheticCodexQuota(w, r) {
			return
		}
		gotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: response.completed\ndata: {\"type\":\"response.completed\"}\n\n")
	}))
	defer upstream.Close()

	c := NewClient("deployment-key", upstream.URL)
	c.codexBaseURL = upstream.URL

	prep := providers.PreparedRequest{
		Body: []byte(`{"model":"gpt-5.6-sol","input":"hi","stream":true,"max_output_tokens":16000,` +
			`"temperature":1,"top_p":1,"metadata":{"a":"b"},"service_tier":"auto","truncation":"auto",` +
			`"parallel_tool_calls":true}`),
		Endpoint: providers.EndpointResponses,
		Headers:  make(http.Header),
	}
	err := c.Proxy(
		codexCtx("eyJhbGciOiJ-codex-jwt", "acct-12345"),
		router.Decision{Model: "gpt-5.6-sol", Provider: providers.ProviderOpenAI},
		prep,
		httptest.NewRecorder(),
		httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader("")),
	)
	require.NoError(t, err)

	for _, key := range codexUnsupportedParams {
		assert.False(t, gjson.GetBytes(gotBody, key).Exists(),
			"%s must be stripped: the Codex backend 400s on it", key)
	}
	assert.True(t, gjson.GetBytes(gotBody, "parallel_tool_calls").Bool(),
		"supported params must survive")
	assert.Equal(t, "hi", gjson.GetBytes(gotBody, "input.0.content.0.text").String(), "the turn text must survive")
}

func TestProxy_CodexSubscriptionCredentialRejectsInfrastructureModel(t *testing.T) {
	c := NewClient("deployment-key", "https://api.openai.example")
	prep := providers.PreparedRequest{
		Body:     []byte(`{"model":"gpt-5.4-nano","input":"hi"}`),
		Endpoint: providers.EndpointResponses,
		Headers:  make(http.Header),
	}
	rec := httptest.NewRecorder()
	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", strings.NewReader(""))

	err := c.Proxy(
		codexCtx("eyJhbGciOiJ-codex-jwt", "acct-12345"),
		router.Decision{Model: "gpt-5.4-nano", Provider: providers.ProviderOpenAI},
		prep,
		rec,
		clientReq,
	)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "refusing Codex subscription credential")
}

// TestProxy_CodexCredOnChatEndpointIsRejected guards the credential boundary:
// ChatGPT OAuth is accepted only by the Codex Responses endpoint.
func TestProxy_CodexCredOnChatEndpointIsRejected(t *testing.T) {
	requests := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	c := NewClient("deployment-key", upstream.URL)
	c.codexBaseURL = "https://chatgpt.example.invalid"

	prep := providers.PreparedRequest{Body: []byte(`{"model":"gpt-5.6-sol","messages":[]}`), Headers: make(http.Header)}
	rec := httptest.NewRecorder()
	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(""))

	ctx := codexCtx("eyJhbGciOiJ-codex-jwt", "acct-12345")
	err := c.Proxy(ctx, router.Decision{Model: "gpt-5.6-sol", Provider: providers.ProviderOpenAI}, prep, rec, clientReq)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "codex subscription credentials require a Responses endpoint")
	assert.Zero(t, requests, "Codex OAuth must never be sent to the public Chat Completions endpoint")
}

// TestProxy_NoCodexCredHitsOpenAI confirms the Codex switch is gated on the
// subscription credential: a normal (deployment-key) request still targets
// api.openai.com and sends no ChatGPT-Account-ID header.
func TestProxy_NoCodexCredHitsOpenAI(t *testing.T) {
	var gotPath, gotAccount string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveSyntheticCodexQuota(w, r) {
			return
		}
		gotPath = r.URL.Path
		gotAccount = r.Header.Get("ChatGPT-Account-ID")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()

	c := NewClient("deployment-key", upstream.URL)
	c.codexBaseURL = "https://chatgpt.example.invalid" // must NOT be used

	prep := providers.PreparedRequest{Body: []byte(`{"model":"gpt-5.5"}`), Headers: make(http.Header)}
	rec := httptest.NewRecorder()
	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(""))

	err := c.Proxy(context.Background(), router.Decision{Model: "gpt-5.5", Provider: providers.ProviderOpenAI}, prep, rec, clientReq)
	require.NoError(t, err)

	assert.Equal(t, "/v1/chat/completions", gotPath)
	assert.Empty(t, gotAccount, "a non-subscription request must not send the Codex account-id header")
}

// TestProxy_ResponsesMaxEffortMatchesPublicModelMenu guards the per-model
// distinction: GPT-5.6 rejects max publicly, while GPT-6 Astra accepts it.
func TestProxy_ResponsesMaxEffortMatchesPublicModelMenu(t *testing.T) {
	for _, tc := range []struct {
		model      string
		wantEffort string
	}{
		{model: "gpt-5.6-sol", wantEffort: "xhigh"},
		{model: "gpt-6-astra", wantEffort: "max"},
	} {
		t.Run(tc.model, func(t *testing.T) {
			var gotPath string
			var gotBody []byte
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if serveSyntheticCodexQuota(w, r) {
					return
				}
				gotPath = r.URL.Path
				gotBody, _ = io.ReadAll(r.Body)
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, "event: response.completed\ndata: {\"type\":\"response.completed\"}\n\n")
			}))
			defer upstream.Close()

			c := NewClient("deployment-key", upstream.URL)
			c.codexBaseURL = "https://chatgpt.example.invalid"
			body := []byte(`{"model":"` + tc.model + `","input":"hi","stream":true,"reasoning":{"effort":"max","summary":"detailed"}}`)
			prep := providers.PreparedRequest{Body: body, Endpoint: providers.EndpointResponses, Headers: make(http.Header)}
			err := c.Proxy(
				context.Background(),
				router.Decision{Model: tc.model, Provider: providers.ProviderOpenAI},
				prep,
				httptest.NewRecorder(),
				httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", strings.NewReader("")),
			)
			require.NoError(t, err)

			assert.Equal(t, "/v1/responses", gotPath)
			assert.Equal(t, tc.wantEffort, gjson.GetBytes(gotBody, "reasoning.effort").String())
			assert.Equal(t, "detailed", gjson.GetBytes(gotBody, "reasoning.summary").String())
		})
	}
}

// TestProxy_ResponsesMaxEffortUnchangedWithCodexCred confirms the clamp is
// scoped to the non-Codex-backend branch; the Codex backend accepts "max" natively.
func TestProxy_ResponsesMaxEffortUnchangedWithCodexCred(t *testing.T) {
	var gotBody []byte
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveSyntheticCodexQuota(w, r) {
			return
		}
		gotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "event: response.completed\ndata: {\"type\":\"response.completed\"}\n\n")
	}))
	defer upstream.Close()

	c := NewClient("deployment-key", upstream.URL)
	c.codexBaseURL = upstream.URL

	body := []byte(`{"model":"gpt-5.6-sol","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}],"store":false,"stream":true,"reasoning":{"effort":"max","summary":"detailed"}}`)
	prep := providers.PreparedRequest{Body: body, Endpoint: providers.EndpointResponses, Headers: make(http.Header)}
	rec := httptest.NewRecorder()
	clientReq := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", strings.NewReader(""))

	ctx := codexCtx("eyJhbGciOiJ-codex-jwt", "acct-12345")
	err := c.Proxy(ctx, router.Decision{Model: "gpt-5.6-sol", Provider: providers.ProviderOpenAI}, prep, rec, clientReq)
	require.NoError(t, err)

	assert.Equal(t, body, gotBody, "the Codex backend understands 'max' natively; the body must not be altered")
}

// The Codex backend only streams, so a non-streaming Responses caller (the
// Copilot SDK default) must get the terminal snapshot back as one JSON body.
func TestProxy_CodexSubscriptionServesNonStreamingCaller(t *testing.T) {
	for _, extraBodyField := range []string{``, `,"stream":false`} {
		t.Run("stream="+extraBodyField, func(t *testing.T) {
			var gotBody []byte
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if serveSyntheticCodexQuota(w, r) {
					return
				}
				gotBody, _ = io.ReadAll(r.Body)
				if !gjson.GetBytes(gotBody, "stream").Bool() {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = io.WriteString(w, `{"detail":"Stream must be set to true"}`)
					return
				}
				_, _ = io.WriteString(w, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_1\",\"status\":\"in_progress\",\"output\":[]}}\n\n")
				_, _ = io.WriteString(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"output_index\":0,\"delta\":\"siraP\"}\n\n")
				_, _ = io.WriteString(w, "event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"status\":\"completed\",\"content\":[{\"type\":\"output_text\",\"text\":\"siraP\"}]}}\n\n")
				_, _ = io.WriteString(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"object\":\"response\",\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":3,\"output_tokens\":2}}}\n\n")
			}))
			defer upstream.Close()

			c := NewClient("deployment-key", upstream.URL)
			c.codexBaseURL = upstream.URL
			rec := httptest.NewRecorder()
			err := c.Proxy(
				codexCtx("eyJhbGciOiJ-codex-jwt", "acct-12345"),
				router.Decision{Model: "gpt-5.6-sol", Provider: providers.ProviderOpenAI},
				providers.PreparedRequest{
					Body:     []byte(`{"model":"gpt-5.6-sol","input":[{"role":"user","content":"Paris backwards"}]` + extraBodyField + `}`),
					Endpoint: providers.EndpointResponses,
					Headers:  make(http.Header),
				},
				rec,
				httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", strings.NewReader("")),
			)
			require.NoError(t, err)

			assert.True(t, gjson.GetBytes(gotBody, "stream").Bool(), "the Codex backend 400s unless stream is true")
			require.Equal(t, http.StatusOK, rec.Code)
			assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
			body := rec.Body.Bytes()
			require.True(t, gjson.ValidBytes(body), "caller asked for one JSON body, got %q", body)
			assert.Equal(t, "resp_1", gjson.GetBytes(body, "id").String())
			assert.Equal(t, "completed", gjson.GetBytes(body, "status").String())
			assert.Equal(t, "siraP", gjson.GetBytes(body, "output.0.content.0.text").String())
			assert.Equal(t, int64(2), gjson.GetBytes(body, "usage.output_tokens").Int())
		})
	}
}

func TestProxy_CodexNonStreamingFailureLeavesDownstreamHeadersUntouched(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{
			name: "response failed",
			body: "event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\"}}\n\n",
		},
		{
			name: "truncated stream",
			body: "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_1\",\"status\":\"in_progress\"}}\n\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if serveSyntheticCodexQuota(w, r) {
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("X-Request-Id", "upstream-request-id")
				_, _ = io.WriteString(w, tc.body)
			}))
			defer upstream.Close()

			client := NewClient("deployment-key", upstream.URL)
			client.codexBaseURL = upstream.URL
			rec := httptest.NewRecorder()
			err := client.Proxy(
				codexCtx("eyJhbGciOiJ-codex-jwt", "acct-12345"),
				router.Decision{Model: "gpt-5.6-sol", Provider: providers.ProviderOpenAI},
				providers.PreparedRequest{
					Body:     []byte(`{"model":"gpt-5.6-sol","input":"hi"}`),
					Endpoint: providers.EndpointResponses,
					Headers:  make(http.Header),
				},
				rec,
				httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", strings.NewReader("")),
			)

			require.Error(t, err)
			assert.Empty(t, rec.Body.String())
			assert.Empty(t, rec.Header())
			assert.Empty(t, rec.Header().Get("Content-Type"))
			assert.Empty(t, rec.Header().Get("X-Request-Id"))
		})
	}
}

func TestProxy_CodexNonStreamingSuccessForwardsCommittedHeaders(t *testing.T) {
	const frames = "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"status\":\"completed\",\"output\":[]}}\n\n"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveSyntheticCodexQuota(w, r) {
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Request-Id", "upstream-request-id")
		w.Header().Set("Content-Length", strconv.Itoa(len(frames)))
		_, _ = io.WriteString(w, frames)
	}))
	defer upstream.Close()

	client := NewClient("deployment-key", upstream.URL)
	client.codexBaseURL = upstream.URL
	rec := httptest.NewRecorder()
	err := client.Proxy(
		codexCtx("eyJhbGciOiJ-codex-jwt", "acct-12345"),
		router.Decision{Model: "gpt-5.6-sol", Provider: providers.ProviderOpenAI},
		providers.PreparedRequest{
			Body:     []byte(`{"model":"gpt-5.6-sol","input":"hi"}`),
			Endpoint: providers.EndpointResponses,
			Headers:  make(http.Header),
		},
		rec,
		httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", strings.NewReader("")),
	)

	require.NoError(t, err)
	headers := rec.Result().Header
	assert.Equal(t, "application/json", headers.Get("Content-Type"))
	assert.Empty(t, headers.Get("Content-Length"))
	assert.Equal(t, "upstream-request-id", headers.Get("X-Request-Id"))
	assert.True(t, gjson.ValidBytes(rec.Body.Bytes()))
}

func TestProxy_CodexSubscriptionStreamingCallerStillStreams(t *testing.T) {
	const frames = "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"status\":\"completed\",\"output\":[]}}\n\n"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveSyntheticCodexQuota(w, r) {
			return
		}
		_, _ = io.WriteString(w, frames)
	}))
	defer upstream.Close()

	c := NewClient("deployment-key", upstream.URL)
	c.codexBaseURL = upstream.URL
	rec := httptest.NewRecorder()
	err := c.Proxy(
		codexCtx("eyJhbGciOiJ-codex-jwt", "acct-12345"),
		router.Decision{Model: "gpt-5.6-sol", Provider: providers.ProviderOpenAI},
		providers.PreparedRequest{
			Body:     []byte(`{"model":"gpt-5.6-sol","input":"hi","stream":true}`),
			Endpoint: providers.EndpointResponses,
			Headers:  make(http.Header),
		},
		rec,
		httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", strings.NewReader("")),
	)
	require.NoError(t, err)
	assert.Equal(t, frames, rec.Body.String())
}

func TestProxy_CodexSubscriptionIgnoresBYOKBaseURL(t *testing.T) {
	var codexPath string
	codex := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveSyntheticCodexQuota(w, r) {
			return
		}
		codexPath = r.URL.Path
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: response.completed\ndata: {\"type\":\"response.completed\"}\n\n")
	}))
	defer codex.Close()
	customerEndpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("a Codex subscription bearer must never reach a BYOK base URL, got %s", r.URL.Path)
		w.WriteHeader(http.StatusTeapot)
	}))
	defer customerEndpoint.Close()

	c := NewClient("deployment-key", "https://api.openai.example.invalid")
	c.codexBaseURL = codex.URL
	ctx := context.WithValue(context.Background(), requestcontext.CredentialsContextKey{}, &requestcontext.Credentials{
		APIKey:    []byte("eyJhbGciOiJ-codex-jwt"),
		AccountID: []byte("acct-12345"),
		Source:    "codex_subscription",
		OAuth:     true,
		BaseURL:   customerEndpoint.URL,
	})
	prep := providers.PreparedRequest{Body: []byte(`{"model":"gpt-5.6-sol","input":"hi","stream":true}`), Endpoint: providers.EndpointResponses, Headers: make(http.Header)}

	err := c.Proxy(ctx, router.Decision{Model: "gpt-5.6-sol", Provider: providers.ProviderOpenAI}, prep, httptest.NewRecorder(),
		httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", strings.NewReader("")))

	require.NoError(t, err)
	assert.Equal(t, "/responses", codexPath)
}
