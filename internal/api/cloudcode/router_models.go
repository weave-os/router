package cloudcode

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"weave-os/router/internal/router/catalog"
)

const (
	routerModelTag       = "Weave Router"
	routerModelEnumStart = 1601
	disabledModelSuffix  = "-disabled"
	defaultOutputTokens  = 128_000
)

type routerModel struct {
	id, displayName, apiProvider, modelProvider string
}

var routerModels = []routerModel{
	{"claude-opus-5-5", "Claude Opus 5.5", "API_PROVIDER_ANTHROPIC_VERTEX", "MODEL_PROVIDER_ANTHROPIC"},
	{"claude-sonnet-5-5", "Claude Sonnet 5.5", "API_PROVIDER_ANTHROPIC_VERTEX", "MODEL_PROVIDER_ANTHROPIC"},
	{"claude-haiku-5-5", "Claude Haiku 5.5", "API_PROVIDER_ANTHROPIC_VERTEX", "MODEL_PROVIDER_ANTHROPIC"},
	{"gpt-6.2-sol", "GPT-6.2 Sol", "API_PROVIDER_OPENAI_VERTEX", "MODEL_PROVIDER_OPENAI"},
	{"gpt-6.2-astra", "GPT-6.2 Astra", "API_PROVIDER_OPENAI_VERTEX", "MODEL_PROVIDER_OPENAI"},
	{"gpt-6.1-terra", "GPT-6.1 Terra", "API_PROVIDER_OPENAI_VERTEX", "MODEL_PROVIDER_OPENAI"},
	{catalog.ModelGPT6Luna, "GPT-6 Luna", "API_PROVIDER_OPENAI_VERTEX", "MODEL_PROVIDER_OPENAI"},
}

func isRouterModel(id string) bool {
	for _, model := range routerModels {
		if model.id == id {
			return true
		}
	}
	return false
}

func addRouterModels(body []byte) ([]byte, error) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var modelList map[string]any
	if err := decoder.Decode(&modelList); err != nil {
		return nil, err
	}
	models, ok := modelList["models"].(map[string]any)
	if !ok {
		return nil, errors.New("model list has no models")
	}
	usedEnums := map[any]bool{}
	for _, entry := range models {
		if fields, ok := entry.(map[string]any); ok {
			usedEnums[fields["model"]] = true
		}
	}
	replaced := dropDisabledRouterModels(models)
	defaultEntry, _ := models[fmt.Sprint(modelList["defaultAgentModelId"])].(map[string]any)
	enum := routerModelEnumStart
	var added []string
	for _, model := range routerModels {
		catalogEntry, known := catalog.ByID(model.id)
		if _, listed := models[model.id]; listed || !known {
			continue
		}
		for usedEnums[placeholderEnum(enum)] {
			enum++
		}
		usedEnums[placeholderEnum(enum)] = true
		models[model.id] = routerModelEntry(model, catalogEntry, placeholderEnum(enum), defaultEntry)
		added = append(added, model.id)
	}
	updateAgentModelSorts(modelList, replaced, added)
	return json.Marshal(modelList)
}

func placeholderEnum(n int) string {
	return fmt.Sprintf("MODEL_PLACEHOLDER_M%d", n)
}

func dropDisabledRouterModels(models map[string]any) map[string]bool {
	replaced := map[string]bool{}
	for id, entry := range models {
		fields, _ := entry.(map[string]any)
		base, disabled := strings.CutSuffix(id, disabledModelSuffix)
		if disabled && fields["disabled"] == true && isRouterModel(base) {
			delete(models, id)
			replaced[id] = true
		}
	}
	return replaced
}

func routerModelEntry(model routerModel, catalogEntry catalog.Model, enum string, defaultEntry map[string]any) map[string]any {
	maxOutputTokens := catalogEntry.MaxOutputTokens
	if maxOutputTokens == 0 {
		maxOutputTokens = defaultOutputTokens
	}
	entry := map[string]any{
		"displayName":      model.displayName,
		"model":            enum,
		"apiProvider":      model.apiProvider,
		"modelProvider":    model.modelProvider,
		"supportsImages":   catalog.AcceptsImages(model.id),
		"supportsThinking": true,
		"recommended":      true,
		"maxTokens":        catalogEntry.ContextWindowOrDefault(),
		"maxOutputTokens":  maxOutputTokens,
		"tagTitle":         routerModelTag,
	}
	for _, inherited := range []string{"quotaInfo", "supportedMimeTypes"} {
		if value, ok := defaultEntry[inherited]; ok {
			entry[inherited] = value
		}
	}
	return entry
}

func updateAgentModelSorts(modelList map[string]any, replaced map[string]bool, added []string) {
	sorts, _ := modelList["agentModelSorts"].([]any)
	for i, sort := range sorts {
		groups, _ := sort.(map[string]any)["groups"].([]any)
		for j, group := range groups {
			fields, _ := group.(map[string]any)
			ids, _ := fields["modelIds"].([]any)
			kept := make([]any, 0, len(ids)+len(added))
			for _, id := range ids {
				if !replaced[fmt.Sprint(id)] {
					kept = append(kept, id)
				}
			}
			if i == 0 && j == 0 {
				for _, id := range added {
					kept = append(kept, id)
				}
			}
			fields["modelIds"] = kept
		}
	}
}
