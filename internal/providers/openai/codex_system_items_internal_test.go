package openai

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProxy_CodexSystemDemotionChangesOnlyTheRoleValue(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "interleaved items keep order, spacing and escapes",
			input: `[ {"role" : "system","content":"a\u00e9\"<&>"}, {"type":"function_call","arguments":"{\"role\":\"system\"}"},{"content":"é","role":"system"} ,{"role":"user","content":"system"}]`,
			want:  `[ {"role" : "developer","content":"a\u00e9\"<&>"}, {"type":"function_call","arguments":"{\"role\":\"system\"}"},{"content":"é","role":"developer"} ,{"role":"user","content":"system"}]`,
		},
		{
			name:  "nested roles are left alone",
			input: `[{"type":"message","content":[{"role":"system"}],"role":"user"},{"meta":{"role":"system"},"role":"system"}]`,
			want:  `[{"type":"message","content":[{"role":"system"}],"role":"user"},{"meta":{"role":"system"},"role":"developer"}]`,
		},
		{
			name:  "escaped key and value spellings",
			input: `[{"\u0072ole":"system"},{"role":"\u0073ystem"}]`,
			want:  `[{"\u0072ole":"developer"},{"role":"developer"}]`,
		},
		{
			name:  "duplicate role keys",
			input: `[{"role":"system","role":"system"},{"role":"user","role":"system"}]`,
			want:  `[{"role":"developer","role":"system"},{"role":"user","role":"system"}]`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sent []byte
			upstream := syntheticCodexBackend(t, &sent)
			defer upstream.Close()
			client := NewClient("deployment-key", "https://api.openai.example.invalid")
			client.SetCodexBaseURL(upstream.URL)
			body := `{"model":"gpt-6-luna","input":` + tc.input + `,"store":false,"stream":true}`
			prepared := []byte(body)

			err := client.Proxy(codexCtx("synthetic-codex-jwt", "synthetic-account"),
				router.Decision{Model: "gpt-6-luna", Provider: providers.ProviderOpenAI},
				providers.PreparedRequest{Body: prepared, Endpoint: providers.EndpointResponses, Headers: make(http.Header)},
				httptest.NewRecorder(),
				httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", nil))

			require.NoError(t, err)
			assert.Equal(t, `{"model":"gpt-6-luna","input":`+tc.want+`,"store":false,"stream":true}`, string(sent))
			assert.Equal(t, body, string(prepared), "a rotated account must be able to reuse the prepared body")
		})
	}
}

func TestCodexDispatchBodyKeepsUnusualInputHandling(t *testing.T) {
	for _, tc := range []struct {
		name    string
		input   string
		want    string
		wantErr string
	}{
		{name: "object", input: `{"role":"system","content":"x"}`, want: `{"role":"system","content":"x","0":{"role":"developer"}}`},
		{name: "object with an object member named 0", input: `{"role":"system","0":{"role":"user"}}`, want: `{"role":"system","0":{"role":"developer"}}`},
		{name: "object with a list member named 0", input: `{"role":"system","0":[]}`, wantErr: "cannot set array element for non-numeric key 'role'"},
		{name: "object with escaped and duplicate roles", input: `{"\u0072ole":"s\u0079stem","role":"user"}`, want: `{"\u0072ole":"s\u0079stem","role":"user","0":{"role":"developer"}}`},
		{name: "object without a system role", input: `{"role":"user"}`, want: `{"role":"user"}`},
		{name: "null", input: `null`, want: `null`},
		{name: "number", input: `7`, want: `7`},
		{name: "duplicate input keys use the first", input: `{"role":"system"},"input":[{"role":"system"}]`, want: `{"role":"system","0":{"role":"developer"}},"input":[{"role":"system"}]`},
		{name: "list that is not valid JSON", input: `[NaN,{"role":"user"},{"role":"system"}]`, want: `[NaN,{"role":"developer"},{"role":"system"}]`},
		{name: "list holding JSON text", input: `["{\"role\":\"system\"}",{"role":"system"}]`, want: `["{\"role\":\"system\"}",{"role":"developer"}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"model":"gpt-6-luna","input":` + tc.input + `,"store":false,"stream":true}`
			prepared := []byte(body)

			shaped, collect, err := codexDispatchBody(prepared)

			assert.Equal(t, body, string(prepared))
			assert.False(t, collect)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				assert.Nil(t, shaped)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, `{"model":"gpt-6-luna","input":`+tc.want+`,"store":false,"stream":true}`, string(shaped))
		})
	}
}

func manySystemItemsBody(items int) []byte {
	return []byte(`{"model":"gpt-6-luna","input":[` +
		strings.TrimSuffix(strings.Repeat(`{"role":"system","content":"note"},{"role":"user","content":"ok"},`, items), ",") +
		`],"store":false,"stream":true}`)
}

func TestCodexDispatchBodyAllocationsDoNotGrowPerSystemItem(t *testing.T) {
	body := manySystemItemsBody(400)

	allocations := testing.AllocsPerRun(5, func() {
		_, _, err := codexDispatchBody(body)
		require.NoError(t, err)
	})

	assert.Less(t, allocations, 100.0)
}

func BenchmarkCodexDispatchBodySystemItems(b *testing.B) {
	body := manySystemItemsBody(400)
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	for b.Loop() {
		if _, _, err := codexDispatchBody(body); err != nil {
			b.Fatal(err)
		}
	}
}
