package translate_test

import (
	"strconv"
	"strings"
	"testing"

	"weave-os/router/internal/translate"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestPrepareOpenAIResponses_PreservesContentPartOrder(t *testing.T) {
	for _, tc := range []struct {
		name     string
		parse    func([]byte) (*translate.RequestEnvelope, error)
		messages string
		input    string
	}{
		{
			name:  "Chat Completions images, files and adjacent text",
			parse: translate.ParseOpenAI,
			messages: `[{"role":"user","content":[
				{"type":"image_url","image_url":{"url":"https://example.test/before.png","detail":"high"}},
				{"type":"text","text":"Before."},{"type":"text","text":""},{"type":"text","text":"Compare with this file."},
				{"type":"file","file":{"file_id":"file_after"}},
				{"type":"text","text":"After."}
			]}]`,
			input: `[{"role":"user","content":[
				{"type":"input_image","image_url":"https://example.test/before.png","detail":"high"},
				{"type":"input_text","text":"Before.\nCompare with this file."},
				{"type":"input_file","file_id":"file_after"},
				{"type":"input_text","text":"After."}
			]}]`,
		},
		{
			name:  "Messages images and text",
			parse: translate.ParseAnthropic,
			messages: `[{"role":"user","content":[
				{"type":"text","text":"Before"},
				{"type":"image","source":{"type":"url","url":"https://example.test/before.png"}},
				{"type":"text","text":"After"},
				{"type":"image","source":{"type":"url","url":"https://example.test/after.png"}}
			]}]`,
			input: `[{"role":"user","content":[
				{"type":"input_text","text":"Before"},
				{"type":"input_image","image_url":"https://example.test/before.png"},
				{"type":"input_text","text":"After"},
				{"type":"input_image","image_url":"https://example.test/after.png"}
			]}]`,
		},
		{
			name:  "Messages tool result before its image and follow-up text",
			parse: translate.ParseAnthropic,
			messages: `[{"role":"assistant","content":[{"type":"tool_use","id":"call_1","name":"capture","input":{}}]},
				{"role":"user","content":[
					{"type":"tool_result","tool_use_id":"call_1","content":[
						{"type":"text","text":"captured"},
						{"type":"image","source":{"type":"url","url":"https://example.test/capture.png"}}]},
					{"type":"text","text":"Explain the capture above."}
				]}]`,
			input: `[{"type":"function_call","call_id":"call_1","name":"capture","arguments":"{}"},
				{"type":"function_call_output","call_id":"call_1","output":"captured"},
				{"role":"user","content":[
					{"type":"input_image","image_url":"https://example.test/capture.png"},
					{"type":"input_text","text":"Explain the capture above."}
				]}]`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{"model":"model","max_tokens":32,"messages":` + tc.messages + `}`)
			env, err := tc.parse(body)
			require.NoError(t, err)
			prepared, err := env.PrepareOpenAIResponses(nil, translate.EmitOptions{TargetModel: "model"})
			require.NoError(t, err)
			require.JSONEq(t, tc.input, gjson.GetBytes(prepared.Body, "input").Raw)
		})
	}
}

func BenchmarkPrepareOpenAIResponsesTextParts(b *testing.B) {
	for _, surface := range []struct {
		name  string
		parse func([]byte) (*translate.RequestEnvelope, error)
	}{
		{"Chat", translate.ParseOpenAI},
		{"Messages", translate.ParseAnthropic},
	} {
		for _, count := range []int{1, 64, 256, 1024} {
			b.Run(surface.name+"/"+strconv.Itoa(count), func(b *testing.B) {
				text := strings.Repeat("x", 100)
				part := `{"type":"text","text":"` + text + `"}`
				parts := strings.Repeat(part+",", count-1) + part
				body := []byte(`{"model":"model","max_tokens":32,"messages":[{"role":"user","content":[` + parts + `]}]}`)
				env, err := surface.parse(body)
				require.NoError(b, err)
				opts := translate.EmitOptions{TargetModel: "model"}
				prepared, err := env.PrepareOpenAIResponses(nil, opts)
				require.NoError(b, err)
				want := strings.Repeat(text+"\n", count-1) + text
				require.Equal(b, want, gjson.GetBytes(prepared.Body, "input.0.content.0.text").String())

				b.ReportAllocs()
				for b.Loop() {
					if _, err := env.PrepareOpenAIResponses(nil, opts); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
