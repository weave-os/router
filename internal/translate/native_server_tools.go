package translate

import (
	"regexp"
	"strings"

	"weave-os/router/internal/jsonpath"
)

var anthropicServerToolType = regexp.MustCompile(`^(web_search|web_fetch|code_execution)_\d{8}$`)

var anthropicAdvisorToolType = regexp.MustCompile(`^advisor_\d{8}$`)

var openAIServerToolTypes = map[string]struct{}{
	"web_search":           {},
	"web_search_preview":   {},
	"file_search":          {},
	"computer_use_preview": {},
}

type NativeServerTool struct {
	Name string
	Type string
}

func (e *RequestEnvelope) NativeServerTools() []NativeServerTool {
	if e == nil {
		return nil
	}
	return nativeServerToolsFromBody(e.structuralBody(), e.format)
}

func (e *RequestEnvelope) AdvisorToolModel() string {
	if e.format != FormatAnthropic {
		return ""
	}
	model := ""
	jsonpath.GetBytes(e.body, "tools").ForEach(func(_, tool jsonpath.Result) bool {
		if anthropicAdvisorToolType.MatchString(strings.TrimSpace(tool.Get("type").String())) {
			model = strings.TrimSpace(tool.Get("model").String())
			return false
		}
		return true
	})
	return model
}

func nativeServerToolsFromBody(body []byte, format Format) []NativeServerTool {
	tools := jsonpath.GetBytes(body, "tools")
	if !tools.IsArray() {
		return nil
	}
	out := make([]NativeServerTool, 0)
	tools.ForEach(func(_, tool jsonpath.Result) bool {
		name, typ, ok := nativeServerTool(tool, format)
		if ok {
			out = append(out, NativeServerTool{Name: name, Type: typ})
		}
		return true
	})
	return out
}

func nativeServerTool(tool jsonpath.Result, format Format) (name, typ string, ok bool) {
	switch format {
	case FormatAnthropic:
		typ = strings.TrimSpace(tool.Get("type").String())
		if !anthropicServerToolType.MatchString(typ) || jsonFieldExists(tool, "input_schema") {
			return "", "", false
		}
		name = strings.TrimSpace(tool.Get("name").String())
		if name == "" {
			name = typ[:strings.LastIndexByte(typ, '_')]
		}
		return name, typ, true
	case FormatOpenAI:
		typ = strings.TrimSpace(tool.Get("type").String())
		if _, exists := openAIServerToolTypes[typ]; !exists {
			return "", "", false
		}
		name = strings.TrimSpace(tool.Get("name").String())
		if name == "" {
			name = typ
		}
		return name, typ, true
	case FormatGemini:
		for _, key := range [...]string{"googleSearch", "google_search"} {
			if jsonFieldExists(tool, key) {
				return key, key, true
			}
		}
	case FormatOpenAIResponses:
	}
	return "", "", false
}

func jsonFieldExists(value jsonpath.Result, path string) bool {
	return value.Get(path).Raw != ""
}
