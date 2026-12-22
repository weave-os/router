package catalog

import "weave-os/router/internal/providers"

type AntigravityPickerModel struct {
	ID          string
	DisplayName string
	Provider    string
}

var AntigravityPickerModels = []AntigravityPickerModel{
	{ID: "claude-opus-5-5", DisplayName: "Claude Opus 5.5", Provider: providers.ProviderAnthropic},
	{ID: "claude-sonnet-5-5", DisplayName: "Claude Sonnet 5.5", Provider: providers.ProviderAnthropic},
	{ID: "claude-haiku-5-5", DisplayName: "Claude Haiku 5.5", Provider: providers.ProviderAnthropic},
	{ID: "gpt-6.2-sol", DisplayName: "GPT-6.2 Sol", Provider: providers.ProviderOpenAI},
	{ID: "gpt-6.2-astra", DisplayName: "GPT-6.2 Astra", Provider: providers.ProviderOpenAI},
	{ID: "gpt-6.3-astra", DisplayName: "GPT-6.3 Astra", Provider: providers.ProviderOpenAI},
	{ID: "gpt-6.1-terra", DisplayName: "GPT-6.1 Terra", Provider: providers.ProviderOpenAI},
	{ID: ModelGPT6Luna, DisplayName: "GPT-6 Luna", Provider: providers.ProviderOpenAI},
}

func IsAntigravityPickerModel(id string) bool {
	for _, model := range AntigravityPickerModels {
		if model.ID == id {
			return true
		}
	}
	return false
}
