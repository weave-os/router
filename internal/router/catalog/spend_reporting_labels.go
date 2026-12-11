package catalog

import "weave-os/router/internal/providers"

type ReportingLabel struct {
	ID     string
	Vendor string
}

var SpendReportingLabels = []ReportingLabel{
	{ID: "gpt-5.1", Vendor: providers.ProviderOpenAI},
	{ID: "gpt-5.1-codex", Vendor: providers.ProviderOpenAI},
	{ID: "gpt-5.1-codex-mini", Vendor: providers.ProviderOpenAI},
	{ID: "gpt-5.1-codex-max", Vendor: providers.ProviderOpenAI},
	{ID: "gpt-5.2", Vendor: providers.ProviderOpenAI},
	{ID: "gpt-5.2-codex", Vendor: providers.ProviderOpenAI},
	{ID: "gpt-5.3-codex", Vendor: providers.ProviderOpenAI},
	{ID: "gpt-5.3-codex-spark", Vendor: providers.ProviderOpenAI},
	{ID: "gemini-3-pro", Vendor: providers.ProviderGoogle},
	{ID: "gemini-3-flash", Vendor: providers.ProviderGoogle},
	{ID: "grok-4.3", Vendor: "x-ai"},
	{ID: "grok-4.5-beta", Vendor: "x-ai"},
	{ID: "deepseek/deepseek-v3.1", Vendor: "deepseek"},
	{ID: "moonshotai/kimi-k2-thinking", Vendor: "moonshotai"},
	{ID: "qwen/qwen3-coder-30b", Vendor: "qwen"},
	{ID: "qwen/qwen3.5-4b", Vendor: "qwen"},
	{ID: "qwen/qwen3.6-27b", Vendor: "qwen"},
	{ID: "xiaomi/mimo-v2.5", Vendor: "xiaomi"},
	{ID: "z-ai/glm-4.7", Vendor: "z-ai"},
	{ID: "cursor/composer", Vendor: "cursor"},
	{ID: "cursor/composer-1", Vendor: "cursor"},
	{ID: "cursor/composer-1.5", Vendor: "cursor"},
	{ID: "cursor/composer-2", Vendor: "cursor"},
	{ID: "cursor/composer-2-fast", Vendor: "cursor"},
	{ID: "cursor/composer-2.5", Vendor: "cursor"},
	{ID: "cursor/composer-2.5-fast", Vendor: "cursor"},
}

var SpendReportingLabelAliases = map[string]string{
	"codex-5.3":                   "gpt-5.3-codex",
	"gpt-5.3-codex-spark-preview": "gpt-5.3-codex-spark",
	"deepseek/deepseek-chat-v3.1": "deepseek/deepseek-v3.1",
	"qwen3.6-27b-nvfp4":           "qwen/qwen3.6-27b",
}

var SpendReportingDisplayGroups = map[string]string{
	"gemini-3-flash-preview":        "gemini-3-flash",
	"gemini-3-pro-preview":          "gemini-3-pro",
	"deepseek/deepseek-v4-pro-0813": "deepseek/deepseek-v4-pro",
}
