package translate_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"weave-os/router/internal/translate"
	"weave-os/router/internal/translate/toolcheck"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// translateWithEscapeNormalize routes resp through the buffered
// (non-streaming) path of AnthropicSSETranslator with escape normalization
// set to enabled, mirroring how proxy.Service threads the flag down instead
// of a package-level global.
func translateWithEscapeNormalize(t *testing.T, resp []byte, enabled bool) []byte {
	t.Helper()
	rec := httptest.NewRecorder()
	w := translate.NewAnthropicSSETranslator(rec, "deepseek/deepseek-v4-pro", nil).
		WithEscapeNormalize(enabled)
	require.NoError(t, w.Prelude(false)) // buffered path
	w.WriteHeader(http.StatusOK)
	_, err := w.Write(resp)
	require.NoError(t, err)
	require.NoError(t, w.Finalize())
	return rec.Body.Bytes()
}

// editToolUseResponse builds a non-streaming OpenAI response with one tool_call
// whose arguments are the provided JSON object string.
func editToolUseResponse(t *testing.T, toolName, argsJSON string) []byte {
	t.Helper()
	body := map[string]any{
		"id":    "resp_1",
		"model": "deepseek/deepseek-v4-pro",
		"choices": []any{
			map[string]any{
				"message": map[string]any{
					"role": "assistant",
					"tool_calls": []any{
						map[string]any{
							"id":   "call_1",
							"type": "function",
							"function": map[string]any{
								"name":      toolName,
								"arguments": argsJSON,
							},
						},
					},
				},
				"finish_reason": "tool_calls",
			},
		},
	}
	out, err := json.Marshal(body)
	require.NoError(t, err)
	return out
}

// firstToolUseInput pulls the `input` map of the first tool_use block from an
// Anthropic-format response body.
func firstToolUseInput(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var doc map[string]any
	require.NoError(t, json.Unmarshal(body, &doc))
	content, _ := doc["content"].([]any)
	for _, b := range content {
		block, _ := b.(map[string]any)
		if block == nil {
			continue
		}
		if t2, _ := block["type"].(string); t2 == "tool_use" {
			in, _ := block["input"].(map[string]any)
			return in
		}
	}
	t.Fatal("expected at least one tool_use block")
	return nil
}

func TestEscapeNormalize_FlagOff_DoesNothing(t *testing.T) {
	// JSON-encoded `\\n` lands as literal backslash-n after json.Unmarshal.
	resp := editToolUseResponse(t, "Edit", `{"file_path":"a.go","old_string":"foo\\nbar","new_string":"baz"}`)

	out := translateWithEscapeNormalize(t, resp, false)

	input := firstToolUseInput(t, out)
	assert.Equal(t, `foo\nbar`, input["old_string"], "flag off must leave literal backslash-n untouched")
}

func TestEscapeNormalize_FlagOn_RewritesEditArgs(t *testing.T) {
	resp := editToolUseResponse(t, "Edit", `{"file_path":"a.go","old_string":"foo\\nbar","new_string":"baz\\tqux"}`)

	out := translateWithEscapeNormalize(t, resp, true)

	input := firstToolUseInput(t, out)
	assert.Equal(t, "foo\nbar", input["old_string"], "literal backslash-n must become real newline")
	assert.Equal(t, "baz\tqux", input["new_string"], "literal backslash-t must become real tab")
}

func TestEscapeNormalize_FlagOn_LeavesRealNewlinesAlone(t *testing.T) {
	// `\n` in JSON decodes to a real newline before our code sees it; nothing to do.
	resp := editToolUseResponse(t, "Edit", `{"old_string":"foo\nbar","new_string":"baz"}`)

	out := translateWithEscapeNormalize(t, resp, true)

	input := firstToolUseInput(t, out)
	assert.Equal(t, "foo\nbar", input["old_string"], "already-correct newlines pass through unchanged")
}

func TestEscapeNormalize_FlagOn_SkipsNonEditTools(t *testing.T) {
	cases := []string{"Read", "Bash", "Grep"}
	for _, name := range cases {
		t.Run(name, func(t *testing.T) {
			resp := editToolUseResponse(t, name, `{"command":"echo foo\\nbar"}`)
			out := translateWithEscapeNormalize(t, resp, true)
			input := firstToolUseInput(t, out)
			assert.Equal(t, `echo foo\nbar`, input["command"], "non-edit tools must not be rewritten")
		})
	}
}

func TestEscapeNormalize_FlagOn_SkipsFilePath(t *testing.T) {
	resp := editToolUseResponse(t, "Edit", `{"file_path":"weird\\npath.go","old_string":"foo\\nbar"}`)

	out := translateWithEscapeNormalize(t, resp, true)

	input := firstToolUseInput(t, out)
	assert.Equal(t, `weird\npath.go`, input["file_path"], "file_path is excluded — paths can have backslashes legitimately")
	assert.Equal(t, "foo\nbar", input["old_string"], "old_string still rewritten alongside")
}

func TestEscapeNormalize_FlagOn_RewritesMultiEditNestedEdits(t *testing.T) {
	// MultiEdit's real shape nests per-edit fields inside an `edits` array.
	// A flat-only walk would silently skip the strings that actually need
	// repairing.
	args := `{
		"file_path":"a.go",
		"edits":[
			{"old_string":"foo\\nbar","new_string":"baz"},
			{"old_string":"alpha","new_string":"beta\\tgamma"}
		]
	}`
	resp := editToolUseResponse(t, "MultiEdit", args)

	out := translateWithEscapeNormalize(t, resp, true)

	input := firstToolUseInput(t, out)
	assert.Equal(t, "a.go", input["file_path"])
	edits, ok := input["edits"].([]any)
	require.True(t, ok, "edits must round-trip as array")
	require.Len(t, edits, 2)

	first, _ := edits[0].(map[string]any)
	assert.Equal(t, "foo\nbar", first["old_string"], "first edit's old_string must be unescaped")
	assert.Equal(t, "baz", first["new_string"])

	second, _ := edits[1].(map[string]any)
	assert.Equal(t, "alpha", second["old_string"])
	assert.Equal(t, "beta\tgamma", second["new_string"], "second edit's new_string must be unescaped")
}

func TestEscapeNormalize_FlagOn_CaseInsensitiveToolName(t *testing.T) {
	for _, name := range []string{"edit", "EDIT", "Write", "MultiEdit"} {
		t.Run(name, func(t *testing.T) {
			resp := editToolUseResponse(t, name, `{"old_string":"x\\nx","content":"y\\ny"}`)
			out := translateWithEscapeNormalize(t, resp, true)
			input := firstToolUseInput(t, out)
			if v, ok := input["old_string"]; ok {
				assert.Equal(t, "x\nx", v)
			}
			if v, ok := input["content"]; ok {
				assert.Equal(t, "y\ny", v)
			}
		})
	}
}

type streamedToolDelta struct {
	index   int
	id      string
	name    string
	argPart string
}

func translateStreamDeltasWithEscapeNormalize(
	t *testing.T,
	deltas []streamedToolDelta,
	enabled bool,
	validator *toolcheck.Validator,
) ([]byte, []toolcheck.Issue) {
	t.Helper()
	rec := httptest.NewRecorder()
	w := translate.NewAnthropicSSETranslator(rec, "deepseek/deepseek-v4-pro", nil).
		WithEscapeNormalize(enabled)
	if validator != nil {
		w = w.WithToolValidator(validator)
	}
	require.NoError(t, w.Prelude(true))
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)

	writeChunk := func(payload map[string]any) {
		raw, err := json.Marshal(payload)
		require.NoError(t, err)
		_, err = w.Write(append(append([]byte("data: "), raw...), '\n', '\n'))
		require.NoError(t, err)
	}

	for _, d := range deltas {
		fn := map[string]any{"arguments": d.argPart}
		tc := map[string]any{"index": d.index, "function": fn}
		if d.id != "" {
			tc["id"] = d.id
			tc["type"] = "function"
		}
		if d.name != "" {
			fn["name"] = d.name
		}
		writeChunk(map[string]any{
			"id":    "chatcmpl_1",
			"model": "deepseek/deepseek-v4-pro",
			"choices": []any{
				map[string]any{
					"index": 0,
					"delta": map[string]any{
						"role":       "assistant",
						"tool_calls": []any{tc},
					},
				},
			},
		})
	}

	writeChunk(map[string]any{
		"id":    "chatcmpl_1",
		"model": "deepseek/deepseek-v4-pro",
		"choices": []any{
			map[string]any{
				"index":         0,
				"delta":         map[string]any{},
				"finish_reason": "tool_calls",
			},
		},
	})
	_, err := w.Write([]byte("data: [DONE]\n\n"))
	require.NoError(t, err)
	require.NoError(t, w.Finalize())
	return rec.Body.Bytes(), w.Summary().ToolCallIssues
}

func streamedToolUseRawInputs(t *testing.T, sseBody []byte) []string {
	t.Helper()
	partialsByBlock := map[int]*strings.Builder{}
	var blockOrder []int
	for _, record := range bytes.Split(sseBody, []byte("\n\n")) {
		var dataLine []byte
		for _, line := range bytes.Split(record, []byte("\n")) {
			if rest, ok := bytes.CutPrefix(line, []byte("data: ")); ok {
				dataLine = rest
			}
		}
		if len(dataLine) == 0 {
			continue
		}
		var evt struct {
			Type  string `json:"type"`
			Index int    `json:"index"`
			Delta struct {
				Type        string `json:"type"`
				PartialJSON string `json:"partial_json"`
			} `json:"delta"`
		}
		require.NoError(t, json.Unmarshal(dataLine, &evt))
		if evt.Type != "content_block_delta" || evt.Delta.Type != "input_json_delta" {
			continue
		}
		b, ok := partialsByBlock[evt.Index]
		if !ok {
			b = &strings.Builder{}
			partialsByBlock[evt.Index] = b
			blockOrder = append(blockOrder, evt.Index)
		}
		b.WriteString(evt.Delta.PartialJSON)
	}
	raws := make([]string, 0, len(blockOrder))
	for _, idx := range blockOrder {
		raws = append(raws, partialsByBlock[idx].String())
	}
	return raws
}

func streamedToolUseInputs(t *testing.T, sseBody []byte) []map[string]any {
	t.Helper()
	raws := streamedToolUseRawInputs(t, sseBody)
	inputs := make([]map[string]any, 0, len(raws))
	for _, raw := range raws {
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(raw), &m))
		inputs = append(inputs, m)
	}
	return inputs
}

func TestEscapeNormalize_Stream_FlagOff_DoesNothing(t *testing.T) {
	out, issues := translateStreamDeltasWithEscapeNormalize(t, []streamedToolDelta{
		{index: 0, id: "call_1", name: "Edit", argPart: `{"file_path":"a.go","old_string":"foo\`},
		{index: 0, argPart: `\nbar","new_string":"baz"}`},
	}, false, nil)

	require.Empty(t, issues)
	inputs := streamedToolUseInputs(t, out)
	require.Len(t, inputs, 1)
	assert.Equal(t, `foo\nbar`, inputs[0]["old_string"])
}

func TestEscapeNormalize_Stream_FlagOn_RewritesFragmentedEditArgs(t *testing.T) {
	out, issues := translateStreamDeltasWithEscapeNormalize(t, []streamedToolDelta{
		{index: 0, id: "call_1", name: "edit", argPart: `{"file_path":"weird\\npath.go","old_string":"foo\`},
		{index: 0, argPart: `\nbar\`},
		{index: 0, argPart: `\r\`},
		{index: 0, argPart: `\nbaz","new_string":"qux\\tquux"}`},
	}, true, nil)

	require.Empty(t, issues)
	inputs := streamedToolUseInputs(t, out)
	require.Len(t, inputs, 1)
	assert.Equal(t, `weird\npath.go`, inputs[0]["file_path"])
	assert.Equal(t, "foo\nbar\r\nbaz", inputs[0]["old_string"])
	assert.Equal(t, "qux\tquux", inputs[0]["new_string"])
}

func TestEscapeNormalize_Stream_FlagOn_InterleavedParallelEditAndNonEdit(t *testing.T) {
	out, issues := translateStreamDeltasWithEscapeNormalize(t, []streamedToolDelta{
		{index: 0, id: "call_edit", name: "MultiEdit", argPart: `{"file_path":"a.go","edits":[{"old_string":"a\`},
		{index: 1, id: "call_bash", name: "Bash", argPart: `{"command":"printf foo\`},
		{index: 0, argPart: `\nb","new_string":"c\\td"}]}`},
		{index: 1, argPart: `\nbar"}`},
	}, true, nil)

	require.Empty(t, issues)
	inputs := streamedToolUseInputs(t, out)
	require.Len(t, inputs, 2)
	edits, ok := inputs[0]["edits"].([]any)
	require.True(t, ok)
	require.Len(t, edits, 1)
	first, ok := edits[0].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "a\nb", first["old_string"])
	assert.Equal(t, "c\td", first["new_string"])
	assert.Equal(t, `printf foo\nbar`, inputs[1]["command"])
}

func TestEscapeNormalize_Stream_FlagOn_PreservesLargeIntegersAndHTMLChars(t *testing.T) {
	out, issues := translateStreamDeltasWithEscapeNormalize(t, []streamedToolDelta{
		{index: 0, id: "call_1", name: "Write", argPart: `{"file_path":"a.go","content":"if a < b && c > d\\nreturn","revision":9007199254740993}`},
	}, true, nil)

	require.Empty(t, issues)
	raws := streamedToolUseRawInputs(t, out)
	require.Len(t, raws, 1)
	assert.Contains(t, raws[0], `"revision":9007199254740993`)
	assert.Contains(t, raws[0], `if a < b && c > d\nreturn`)
	assert.NotContains(t, raws[0], `\u003c`)
}

func TestEscapeNormalize_Stream_FlagOn_UntouchedJSONPassesThroughVerbatim(t *testing.T) {
	raw := `{"file_path":"a.go","old_string":"if a < b && c > d\nreturn","new_string":"return"}`
	out, issues := translateStreamDeltasWithEscapeNormalize(t, []streamedToolDelta{
		{index: 0, id: "call_1", name: "Edit", argPart: raw},
	}, true, nil)

	require.Empty(t, issues)
	raws := streamedToolUseRawInputs(t, out)
	require.Len(t, raws, 1)
	assert.Equal(t, raw, raws[0])
}

func TestEscapeNormalize_Stream_FlagOn_RunsBeforeSchemaValidationAndPreservesMalformed(t *testing.T) {
	validator := toolcheck.Compile([]byte(`[{
		"name": "Edit",
		"input_schema": {
			"type": "object",
			"properties": {
				"old_string": {"type": "string", "enum": ["foo\nbar"]},
				"new_string": {"type": "string"}
			},
			"required": ["old_string", "new_string"]
		}
	}]`))
	require.NotNil(t, validator)

	out, issues := translateStreamDeltasWithEscapeNormalize(t, []streamedToolDelta{
		{index: 0, id: "call_ok", name: "Edit", argPart: `{"old_string":"foo\\nbar","new_string":"baz"}`},
	}, true, validator)
	require.Empty(t, issues)
	inputs := streamedToolUseInputs(t, out)
	require.Len(t, inputs, 1)
	assert.Equal(t, "foo\nbar", inputs[0]["old_string"])

	_, badIssues := translateStreamDeltasWithEscapeNormalize(t, []streamedToolDelta{
		{index: 0, id: "call_bad", name: "Edit", argPart: `{"old_string":"foo\\nbar"`},
	}, true, validator)
	require.NotEmpty(t, badIssues)
}

func TestEscapeNormalize_SeedToolCalls_BufferedAndStreamParity(t *testing.T) {
	seedMarkup := `<seed:tool_call><function_name>Edit</function_name><argument>{"old_string":"foo\\nbar","new_string":"baz\\tqux"}</argument></seed:tool_call>`
	seedNames := map[string]string{"Edit": "Edit"}

	bufferedPayload, err := json.Marshal(map[string]any{
		"id":    "resp_seed",
		"model": "deepseek/deepseek-v4-pro",
		"choices": []any{
			map[string]any{
				"message":       map[string]any{"role": "assistant", "content": seedMarkup},
				"finish_reason": "stop",
			},
		},
	})
	require.NoError(t, err)

	bufRec := httptest.NewRecorder()
	bufW := translate.NewAnthropicSSETranslator(bufRec, "deepseek/deepseek-v4-pro", nil).
		WithSeedToolCallMarkup(seedNames).
		WithEscapeNormalize(true)
	require.NoError(t, bufW.Prelude(false))
	bufW.WriteHeader(http.StatusOK)
	_, err = bufW.Write(bufferedPayload)
	require.NoError(t, err)
	require.NoError(t, bufW.Finalize())
	bufInput := firstToolUseInput(t, bufRec.Body.Bytes())
	assert.Equal(t, "foo\nbar", bufInput["old_string"])
	assert.Equal(t, "baz\tqux", bufInput["new_string"])

	streamRec := httptest.NewRecorder()
	streamW := translate.NewAnthropicSSETranslator(streamRec, "deepseek/deepseek-v4-pro", nil).
		WithSeedToolCallMarkup(seedNames).
		WithEscapeNormalize(true)
	require.NoError(t, streamW.Prelude(true))
	streamW.Header().Set("Content-Type", "text/event-stream")
	streamW.WriteHeader(http.StatusOK)
	chunk, err := json.Marshal(map[string]any{
		"id":    "chatcmpl_seed",
		"model": "deepseek/deepseek-v4-pro",
		"choices": []any{
			map[string]any{
				"index": 0,
				"delta": map[string]any{"role": "assistant", "content": seedMarkup},
			},
		},
	})
	require.NoError(t, err)
	_, err = streamW.Write(append(append([]byte("data: "), chunk...), '\n', '\n'))
	require.NoError(t, err)
	_, err = streamW.Write([]byte(`data: {"id":"chatcmpl_seed","model":"deepseek/deepseek-v4-pro","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\ndata: [DONE]\n\n"))
	require.NoError(t, err)
	require.NoError(t, streamW.Finalize())

	streamInputs := streamedToolUseInputs(t, streamRec.Body.Bytes())
	require.Len(t, streamInputs, 1)
	assert.Equal(t, bufInput["old_string"], streamInputs[0]["old_string"])
	assert.Equal(t, bufInput["new_string"], streamInputs[0]["new_string"])
}
