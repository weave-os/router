package translate

import (
	"net/http"
	"testing"

	"github.com/tidwall/gjson"

	"weave-os/router/internal/providers"
)

func TestToolResultErrorText(t *testing.T) {
	tests := []struct {
		name    string
		isError bool
		text    string
		want    string
	}{
		{
			name:    "error with text",
			isError: true,
			text:    "something failed",
			want:    "[tool error] something failed",
		},
		{
			name:    "error with empty text",
			isError: true,
			text:    "",
			want:    "[tool error] The tool call failed and returned no output.",
		},
		{
			name:    "no error with text",
			isError: false,
			text:    "success output",
			want:    "success output",
		},
		{
			name:    "no error with empty text",
			isError: false,
			text:    "",
			want:    "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := toolResultErrorText(tt.isError, tt.text)
			if got != tt.want {
				t.Fatalf("toolResultErrorText(%v, %q) = %q, want %q", tt.isError, tt.text, got, tt.want)
			}
		})
	}
}

// The helper test above cannot catch an emitter that stops calling the
// helper, so drive one Anthropic body through all three emitters and check
// the label lands in each wire format. The omitted-is_error case pins the
// no-error path as unchanged.
func TestToolResultErrorText_SurvivesEveryEmitter(t *testing.T) {
	cases := []struct {
		name    string
		isError string
		want    string
	}{
		{"is_error true", `"is_error":true,`, "[tool error] permission denied"},
		{"is_error omitted", "", "permission denied"},
	}
	emitters := []struct {
		name    string
		prepare func(*RequestEnvelope) (providers.PreparedRequest, error)
		path    string
	}{
		{"openai chat", func(e *RequestEnvelope) (providers.PreparedRequest, error) {
			return e.PrepareOpenAI(http.Header{}, EmitOptions{TargetModel: "gpt-5"})
		}, `messages.#(role=="tool").content`},
		{"openai responses", func(e *RequestEnvelope) (providers.PreparedRequest, error) {
			return e.PrepareOpenAIResponses(http.Header{}, EmitOptions{TargetModel: "gpt-5"})
		}, `input.#(type=="function_call_output").output`},
		{"gemini", func(e *RequestEnvelope) (providers.PreparedRequest, error) {
			return e.PrepareGemini(http.Header{}, EmitOptions{TargetModel: "gemini-2.5-pro"})
		}, `contents.#.parts.#.functionResponse.response.result|@flatten|0`},
	}
	for _, tc := range cases {
		body := []byte(`{"model":"claude-sonnet-4-20250514","max_tokens":256,"messages":[` +
			`{"role":"user","content":"run it"},` +
			`{"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"cmd":"ls"}}]},` +
			`{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1",` + tc.isError + `"content":"permission denied"}]}` +
			`]}`)
		for _, em := range emitters {
			t.Run(tc.name+"/"+em.name, func(t *testing.T) {
				env, err := ParseAnthropic(body)
				if err != nil {
					t.Fatal(err)
				}
				prep, err := em.prepare(env)
				if err != nil {
					t.Fatal(err)
				}
				if got := gjson.GetBytes(prep.Body, em.path).String(); got != tc.want {
					t.Fatalf("%s = %q, want %q, in %s", em.name, got, tc.want, prep.Body)
				}
			})
		}
	}
}
