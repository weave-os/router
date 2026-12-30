package translate

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStripRouterReasoningKeepsSurroundingBytes(t *testing.T) {
	const (
		dropped = `{"type":"reasoning","id":"rs_router_1","summary":[]}`
		first   = `{ "role":"user", "content":"a" }`
		second  = `{"role":"user","content":"b"}`
	)
	for name, tc := range map[string]struct{ input, want string }{
		"middle":         {"[ " + first + " , \n " + dropped + "\t,  " + second + " ]", "[ " + first + " \t,  " + second + " ]"},
		"last":           {"[" + first + ", " + dropped + " \n]", "[" + first + " \n]"},
		"first":          {"[ \n" + dropped + " ,  " + first + " ]", "[ \n  " + first + " ]"},
		"leading run":    {"[ " + dropped + " , " + dropped + "\t,\n" + first + "]", "[ \n" + first + "]"},
		"run after kept": {"[" + first + " ,\n" + dropped + "\t, " + dropped + "  , " + second + "]", "[" + first + " \t  , " + second + "]"},
		"everything":     {"[ " + dropped + "\t,\n" + dropped + "  ]", "[ \t  ]"},
	} {
		t.Run(name, func(t *testing.T) {
			stripped, err := StripRouterReasoningFromResponsesInput([]byte("{\"model\" : \"m\", \"input\" : " + tc.input + " ,\n\"stream\":true}\n"))
			require.NoError(t, err)
			assert.Equal(t, "{\"model\" : \"m\", \"input\" : "+tc.want+" ,\n\"stream\":true}\n", string(stripped))
		})
	}
}

func TestStripRouterCommandsKeepsSurroundingBytesAndEscaping(t *testing.T) {
	for name, tc := range map[string]struct{ input, want string }{
		"output string": {
			`[ {"type":"function_call_output", "output" : "Script completed\nOutput:\n/fm gpt-5\n<b>&é" , "z":1e3} ]`,
			`[ {"type":"function_call_output", "output" : "Script completed\nOutput:\n\u003cb\u003e\u0026é" , "z":1e3} ]`,
		},
		"output without other escapes": {
			`[{"type":"custom_tool_call_output","output":"/fm gpt-5\n<b>&"}]`,
			`[{"type":"custom_tool_call_output","output":"<b>&"}]`,
		},
		"text parts": {
			`[{"type":"function_call_output","output":[ {"text":"$fm gpt-5\n\"<b>\"", "type":"input_text"} ,{"type":"input_text","text":"<kept>\/"}, {"type":"input_text","text":"$rf good"} ]}]`,
			`[{"type":"function_call_output","output":[ {"text":"\"\u003cb\u003e\"", "type":"input_text"} ,{"type":"input_text","text":"<kept>\/"}, {"type":"input_text","text":""} ]}]`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			stripped, err := StripRouterCommandsFromResponsesInput([]byte(`{"input" : ` + tc.input + ` }`))
			require.NoError(t, err)
			assert.Equal(t, `{"input" : `+tc.want+` }`, string(stripped))
		})
	}
}

func TestStripRouterReasoningKeepsLoneObjectInputBehavior(t *testing.T) {
	carrier := `"type":"reasoning","id":"rs_gsig_1","encrypted_content":"` + geminiSignatureCarrierContent("call_1", "sig") + `"`
	for name, tc := range map[string]struct{ input, want string }{
		"router item":           {`{"type":"reasoning","id":"rs_router_1", "0" : 1 ,"summary":[]}`, `{"type":"reasoning","id":"rs_router_1" ,"summary":[]}`},
		"leading member":        {`{ "0":{"a":[1,2]} , "type":"reasoning","id":"rs_router_1"}`, `{ "type":"reasoning","id":"rs_router_1"}`},
		"escaped member":        {`{"type":"reasoning","id":"rs_router_1","\u0030":1}`, `{"type":"reasoning","id":"rs_router_1"}`},
		"signature carrier":     {`{` + carrier + `,"0":null}`, `{` + carrier + `}`},
		"no such member":        {`{"type":"reasoning","id":"rs_router_1", "00":1}`, `{"type":"reasoning","id":"rs_router_1", "00":1}`},
		"native reasoning":      {`{"type":"reasoning","id":"rs_native","0":1}`, `{"type":"reasoning","id":"rs_native","0":1}`},
		"encrypted router item": {`{"type":"reasoning","id":"rs_router_1","encrypted_content":"abc","0":1}`, `{"type":"reasoning","id":"rs_router_1","encrypted_content":"abc","0":1}`},
		"message":               {`{"role":"user","content":"rs_router_1","0":1}`, `{"role":"user","content":"rs_router_1","0":1}`},
		"string":                {`"rs_router_1"`, `"rs_router_1"`},
	} {
		t.Run(name, func(t *testing.T) {
			body := []byte(`{"model":"m", "input" : ` + tc.input + ` , "stream":true}`)
			original := string(body)
			stripped, err := StripRouterReasoningFromResponsesInput(body)
			require.NoError(t, err)
			assert.Equal(t, `{"model":"m", "input" : `+tc.want+` , "stream":true}`, string(stripped))
			assert.Equal(t, original, string(body))
		})
	}
}
