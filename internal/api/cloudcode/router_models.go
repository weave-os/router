package cloudcode

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/router/catalog"
	"weave-os/router/internal/router/eligibility"
)

const (
	routerModelTag       = "Weave Router"
	routerModelEnumStart = 1601
	disabledModelSuffix  = "-disabled"
	defaultOutputTokens  = 128_000
)

var cloudCodeProviderEnums = map[string][2]string{
	providers.ProviderAnthropic: {"API_PROVIDER_ANTHROPIC_VERTEX", "MODEL_PROVIDER_ANTHROPIC"},
	providers.ProviderOpenAI:    {"API_PROVIDER_OPENAI_VERTEX", "MODEL_PROVIDER_OPENAI"},
}

func addRouterModels(body []byte, boundary eligibility.Boundary) ([]byte, error) {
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
	usedEnums := map[string]bool{}
	for _, entry := range models {
		fields, _ := entry.(map[string]any)
		if enum, ok := fields["model"].(string); ok {
			usedEnums[enum] = true
		}
	}
	replaced := dropDisabledRouterModels(models)
	defaultEntry, _ := models[fmt.Sprint(modelList["defaultAgentModelId"])].(map[string]any)
	placeholderIndex := routerModelEnumStart
	var added []string
	for _, model := range catalog.AntigravityPickerModels {
		catalogEntry, known := catalog.ByID(model.ID)
		if _, listed := models[model.ID]; listed || !known || !catalog.PermittedBy(boundary, model.ID) {
			continue
		}
		for usedEnums[placeholderEnum(placeholderIndex)] {
			placeholderIndex++
		}
		usedEnums[placeholderEnum(placeholderIndex)] = true
		models[model.ID] = routerModelEntry(model, catalogEntry, placeholderEnum(placeholderIndex), defaultEntry)
		added = append(added, model.ID)
	}
	if defaultID, _ := modelList["defaultAgentModelId"].(string); replaced[defaultID] {
		if base := strings.TrimSuffix(defaultID, disabledModelSuffix); models[base] != nil {
			modelList["defaultAgentModelId"] = base
		}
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
		if disabled && fields["disabled"] == true && catalog.IsAntigravityPickerModel(base) {
			delete(models, id)
			replaced[id] = true
		}
	}
	return replaced
}

func routerModelEntry(model catalog.AntigravityPickerModel, catalogEntry catalog.Model, enum string, defaultEntry map[string]any) map[string]any {
	maxOutputTokens := catalogEntry.MaxOutputTokens
	if maxOutputTokens == 0 {
		maxOutputTokens = defaultOutputTokens
	}
	entry := map[string]any{
		"displayName":      model.DisplayName,
		"model":            enum,
		"apiProvider":      cloudCodeProviderEnums[model.Provider][0],
		"modelProvider":    cloudCodeProviderEnums[model.Provider][1],
		"supportsImages":   catalog.AcceptsImages(model.ID),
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
		sortFields, _ := sort.(map[string]any)
		groups, _ := sortFields["groups"].([]any)
		for j, group := range groups {
			fields, ok := group.(map[string]any)
			if !ok {
				continue
			}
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
