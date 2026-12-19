package translate

import (
	"strconv"

	"github.com/tidwall/gjson"
)

type geminiChatTool struct {
	id   string
	name string
}

func collectGeminiChatTools(messages gjson.Result) map[string]geminiChatTool {
	tools := make(map[string]geminiChatTool)
	used := make(map[string]struct{})
	var suffix int
	messages.ForEach(func(_, msg gjson.Result) bool {
		if msg.Get("role").Str != "assistant" {
			return true
		}
		msg.Get("tool_calls").ForEach(func(_, call gjson.Result) bool {
			sourceID := call.Get("id").Str
			if sourceID == "" {
				return true
			}
			tool := tools[sourceID]
			if tool.id == "" {
				base, _ := extractSignatureFromID(sourceID)
				tool.id = uniqueGeminiChatCallID(base, used, &suffix)
			}
			tool.name = call.Get("function.name").String()
			tools[sourceID] = tool
			return true
		})
		return true
	})
	return tools
}

func uniqueGeminiChatCallID(base string, used map[string]struct{}, suffix *int) string {
	id := base
	for {
		if _, exists := used[id]; id != "" && !exists {
			used[id] = struct{}{}
			return id
		}
		(*suffix)++
		id = base + "_" + strconv.Itoa(*suffix)
	}
}

const (
	geminiFunctionResponseResult = "result"
	geminiFunctionResponseError  = "error"
)

func geminiFunctionResponsePart(id, name, text string, isError bool) string {
	key := geminiFunctionResponseResult
	if isError {
		key = geminiFunctionResponseError
	}
	pw := newJSONWriter()
	pw.Obj()
	pw.Key("functionResponse")
	pw.Obj()
	if id != "" {
		pw.Key("id")
		pw.Str(id)
	}
	pw.Key("name")
	pw.Str(name)
	pw.Key("response")
	pw.Obj()
	pw.Key(key)
	pw.Str(text)
	pw.EndObj()
	pw.EndObj()
	pw.EndObj()
	return string(pw.Bytes())
}
