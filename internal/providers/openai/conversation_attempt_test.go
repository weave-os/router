package openai

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/providers/httputil"
	"weave-os/router/internal/requestcontext"
	"weave-os/router/internal/router"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func proxyStoredConversation(t *testing.T, ctx context.Context, client *Client) error {
	t.Helper()
	request := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", nil)
	prepared := providers.PreparedRequest{
		Body:     []byte(`{"model":"gpt-5","input":"fixture","conversation":{"id":"conv_fixture"}}`),
		Endpoint: providers.EndpointResponses,
	}
	return client.Proxy(ctx, router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5"}, prepared, httptest.NewRecorder(), request)
}

func TestConversationOutcomeDialFailureRemainsRetryable(t *testing.T) {
	dialErr := errors.New("fixture dial failure before a connection exists")
	client := NewClient("fixture-only", "http://127.0.0.1")
	client.http = httputil.NewClient(&http.Transport{
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			return nil, dialErr
		},
	})
	err := proxyStoredConversation(t, t.Context(), client)
	require.ErrorIs(t, err, dialErr)
	require.NotErrorIs(t, err, providers.ErrConversationOutcomeUnknown)
	require.True(t, providers.IsRetryable(err))
}

func TestConversationOutcomeHTTP2Reset(t *testing.T) {
	for _, afterHeaders := range []bool{false, true} {
		name := "before_headers"
		if afterHeaders {
			name = "after_headers"
		}
		t.Run(name, func(t *testing.T) {
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, 2, r.ProtoMajor)
				if afterHeaders {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"id":"resp_fixture"`))
					assert.NoError(t, http.NewResponseController(w).Flush())
				}
				panic(http.ErrAbortHandler)
			}))
			server.EnableHTTP2 = true
			server.StartTLS()
			defer server.Close()
			client := NewClient("fixture-only", server.URL)
			client.http = httputil.NewClient(server.Client().Transport)
			err := proxyStoredConversation(t, t.Context(), client)
			require.ErrorIs(t, err, providers.ErrConversationOutcomeUnknown)
			require.False(t, providers.IsRetryable(err))
		})
	}
}

func TestConversationOutcomeCallerCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"resp_fixture"`))
		assert.NoError(t, http.NewResponseController(w).Flush())
		cancel()
		<-release
	}))
	defer server.Close()
	defer close(release)
	err := proxyStoredConversation(t, ctx, NewClient("fixture-only", server.URL))
	require.ErrorIs(t, err, context.Canceled)
	require.NotErrorIs(t, err, providers.ErrConversationOutcomeUnknown)
}

func TestConversationOutcomeDisallowsHTTP1TransportReplay(t *testing.T) {
	for _, key := range []string{"Idempotency-Key", "X-Idempotency-Key"} {
		t.Run(key, func(t *testing.T) {
			fixture := &conversationConnectionFixture{t: t, key: key}
			server := httptest.NewServer(http.HandlerFunc(fixture.serve))
			defer server.Close()
			client := NewClient("fixture-only", server.URL)
			ctx := context.WithValue(t.Context(), requestcontext.CredentialsContextKey{}, &requestcontext.Credentials{
				ForwardedClientHeaders: []string{key},
			})
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/responses", nil)
			decision := router.Decision{Provider: providers.ProviderOpenAI, Model: "gpt-5"}
			prep := providers.PreparedRequest{Endpoint: providers.EndpointResponses, Body: []byte(`{"model":"gpt-5","input":"warm connection"}`)}
			require.NoError(t, client.Proxy(ctx, decision, prep, httptest.NewRecorder(), req))
			req.Header.Set(key, "fixture-key")
			prep.Body = []byte(`{"model":"gpt-5","input":"fixture","conversation":"conv_fixture"}`)
			err := client.Proxy(ctx, decision, prep, httptest.NewRecorder(), req)
			fixture.mu.Lock()
			appends := fixture.appends
			fixture.mu.Unlock()
			assert.Equal(t, 1, appends)
			require.ErrorIs(t, err, providers.ErrConversationOutcomeUnknown)
		})
	}
}

type conversationConnectionFixture struct {
	t              *testing.T
	key            string
	mu             sync.Mutex
	warmConnection string
	appends        int
}

func (f *conversationConnectionFixture) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, err := io.Copy(io.Discard, r.Body); err != nil {
		f.t.Errorf("read fixture request: %v", err)
	}
	if f.warmConnection == "" {
		f.warmConnection = r.RemoteAddr
	} else {
		assert.Equal(f.t, "fixture-key", r.Header.Get(f.key))
		f.appends++
		if f.appends == 1 {
			assert.Equal(f.t, f.warmConnection, r.RemoteAddr)
			panic(http.ErrAbortHandler)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"status":"completed","output":[]}`)
}

func TestConversationOutcomeFailureOnReadReset(t *testing.T) {
	const failure = `{"status":"failed","error":{"code":"context_length_exceeded"}}`
	const prefix = "event: response.failed\ndata: "
	for _, tc := range []struct {
		name, contentType, body string
		unknown                 bool
	}{
		{"complete_json", "application/json", failure, false},
		{"complete_sse", "text/event-stream", prefix + `{"type":"response.failed","response":` + failure + "}\n\n", false},
		{"invalid_sse", "text/event-stream", prefix + `{"type":"response.failed","response":` + "\n\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				w.Header().Set("Content-Length", "4096")
				_, _ = io.WriteString(w, tc.body)
				if err := http.NewResponseController(w).Flush(); err != nil {
					t.Errorf("flush explicit terminal: %v", err)
				}
				panic(http.ErrAbortHandler)
			}))
			defer server.Close()
			err := proxyStoredConversation(t, t.Context(), NewClient("fixture-only", server.URL))
			if tc.unknown {
				require.ErrorIs(t, err, providers.ErrConversationOutcomeUnknown)
				require.False(t, providers.IsRetryable(err))
				return
			}
			require.NotErrorIs(t, err, providers.ErrConversationOutcomeUnknown)
			var upstream *providers.UpstreamErrorResponse
			require.ErrorAs(t, err, &upstream)
			require.Equal(t, http.StatusBadRequest, upstream.Status)
			require.Contains(t, string(upstream.Body), "context_length_exceeded")
		})
	}
}

func TestConversationOutcome_CleanEOFTail(t *testing.T) {
	const complete = `{"type":"response.completed","response":{"status":"completed"}}`
	for _, tc := range []struct {
		name, tail string
		earlier    int64
		unknown    bool
	}{
		{"empty body", "", 0, true},
		{"valid JSON", complete, 0, false},
		{"partial JSON", `{"id":"r"`, 0, true},
		{"complete final event", "data: " + complete, 40, false},
		{"multi-line data", "data: {\r\ndata: \"type\":\"response.completed\"}", 40, false},
		{"partial event", "data: " + `{"type":"response.completed"`, 40, true},
		{"done marker", "data: [DONE]", 40, false},
		{"unavailable prefix", `{"nested":1}}`, 2 << 20, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.unknown, incompleteConversationTail([]byte(tc.tail), tc.earlier+int64(len(tc.tail)), nil))
		})
	}
}
