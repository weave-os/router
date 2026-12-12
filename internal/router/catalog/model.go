package catalog

type Model struct {
	ID                        string
	Source                    Source
	Tier                      Tier
	HMMTarget                 bool
	CodexSubscription         bool
	ContextWindow             int
	MaxInputTokens            int
	MaxOutputTokens           int
	ToolUseQuality            ToolUseQuality
	AgenticUse                AgenticUse
	ImageInput                ImageInput
	CustomToolInput           CustomToolInput
	ThinkTagReasoning         bool
	AdvisorRank               int
	RequiresSignedToolHistory bool
	ForceModelOnly            bool
	CodexSubscriptionFallback bool
	Providers                 []ProviderBinding
}

func (m Model) ExceedsInputLimit(estimatedTokens int) bool {
	return m.MaxInputTokens > 0 && estimatedTokens > m.MaxInputTokens
}
