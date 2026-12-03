package catalog

func (m Model) PrimaryProvider() string {
	if len(m.Providers) == 0 {
		return ""
	}
	return m.Providers[0].Provider
}

func RequiresSignedToolHistory(model string) bool {
	m, ok := ByID(model)
	return ok && m.RequiresSignedToolHistory
}

type Model struct {
	ID                        string
	Source                    Source
	Tier                      Tier
	HMMTarget                 bool
	CodexSubscription         bool
	ContextWindow             int
	MaxOutputTokens           int
	ToolUseQuality            ToolUseQuality
	AgenticUse                AgenticUse
	ImageInput                ImageInput
	CustomToolInput           CustomToolInput
	ThinkTagReasoning         bool
	NormalizeInlineThinking   bool
	AdvisorRank               int
	RequiresSignedToolHistory bool
	ForceModelOnly            bool
	CodexSubscriptionFallback bool
	Providers                 []ProviderBinding
}

func NormalizeInlineThinkingFor(id string) bool {
	m, ok := ByID(id)
	return ok && m.NormalizeInlineThinking
}
