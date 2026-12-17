package translate

import (
	"sort"
	"strings"

	"weave-os/router/internal/router"

	"github.com/tidwall/gjson"
)

func (e *RequestEnvelope) ToolDescriptors() []router.ToolDescriptor {
	if e == nil {
		return nil
	}
	tools := gjson.GetBytes(e.body, "tools")
	if !tools.IsArray() {
		return nil
	}
	descriptors := make([]router.ToolDescriptor, 0)
	tools.ForEach(func(_, tool gjson.Result) bool {
		if e.format == FormatGemini {
			eachGeminiFunctionDeclarationName(tool, func(name string) {
				descriptors = append(descriptors, router.ToolDescriptor{Name: name})
			})
		}
		name := strings.TrimSpace(tool.Get("name").String())
		if name == "" {
			name = strings.TrimSpace(tool.Get("function.name").String())
		}
		typ := strings.TrimSpace(tool.Get("type").String())
		serverName, serverType, serverExecuted := nativeServerTool(tool, e.format)
		if serverExecuted {
			name = serverName
			typ = serverType
		}
		if name == "" && typ == "" {
			return true
		}
		descriptors = append(descriptors, router.ToolDescriptor{
			Name:           name,
			Type:           typ,
			ServerExecuted: serverExecuted,
		})
		return true
	})
	return descriptors
}

func (e *RequestEnvelope) AvailableToolNames() []string {
	if e == nil {
		return nil
	}
	tools := gjson.GetBytes(e.body, "tools")
	if !tools.IsArray() {
		return nil
	}
	seen := map[string]struct{}{}
	names := make([]string, 0)
	add := func(name string) {
		if _, ok := seen[name]; ok || name == "" {
			return
		}
		seen[name] = struct{}{}
		names = append(names, name)
	}
	tools.ForEach(func(_, tool gjson.Result) bool {
		if e.format == FormatGemini {
			eachGeminiFunctionDeclarationName(tool, add)
		}
		name := strings.TrimSpace(tool.Get("name").String())
		if name == "" {
			name = strings.TrimSpace(tool.Get("function.name").String())
		}
		add(name)
		return true
	})
	sort.Strings(names)
	return names
}

func eachGeminiFunctionDeclarationName(tool gjson.Result, visit func(name string)) {
	geminiPartField(tool, "functionDeclarations", "function_declarations").ForEach(func(_, declaration gjson.Result) bool {
		if name := strings.TrimSpace(declaration.Get("name").String()); name != "" {
			visit(name)
		}
		return true
	})
}

func (e *RequestEnvelope) SeedToolCallNames(wireAliases map[string]string) map[string]string {
	kind, namedTool := anthropicToolChoice(e.body)
	if e.format == FormatOpenAI {
		if gjson.GetBytes(e.body, "n").Int() > 1 {
			return nil
		}
		kind, namedTool = openAIToolChoice(e.body)
	}
	if kind == toolChoiceNone {
		return nil
	}
	var names map[string]string
	for _, tool := range e.ToolDescriptors() {
		if tool.ServerExecuted || tool.Name == "" || (kind == toolChoiceNamed && tool.Name != namedTool) {
			continue
		}
		if names == nil {
			names = make(map[string]string)
		}
		names[tool.Name] = tool.Name
	}
	for alias, original := range wireAliases {
		if _, declared := names[original]; declared {
			names[alias] = original
		}
	}
	return names
}
