package providers

var APIKeyEnvVars = map[string]string{
	ProviderAnthropic:            "ANTHROPIC_API_KEY",
	ProviderOpenAI:               "OPENAI_API_KEY",
	ProviderGoogle:               "GOOGLE_API_KEY",
	ProviderOpenRouter:           "OPENROUTER_API_KEY",
	ProviderTrustedRouter:        "TRUSTEDROUTER_API_KEY",
	ProviderFireworks:            "FIREWORKS_API_KEY",
	ProviderDeepInfra:            "DEEPINFRA_API_KEY",
	ProviderBedrock:              "AWS_BEARER_TOKEN_BEDROCK",
	ProviderMakora:               "MAKORA_API_KEY",
	ProviderMiniMax:              "MINIMAX_API_KEY",
	ProviderTogether:             "TOGETHER_API_KEY",
	ProviderXAI:                  "XAI_API_KEY",
	ProviderMeta:                 "META_API_KEY",
	ProviderWafer:                "WAFER_API_KEY",
	ProviderWaferAnthropic:       "WAFER_API_KEY",
	ProviderConcentrate:          "CONCENTRATE_API_KEY",
	ProviderConcentrateAnthropic: "CONCENTRATE_API_KEY",
	ProviderAnthropicGateway:     "ANTHROPIC_GATEWAY_TOKEN",
	ProviderOpenAIGateway:        "OPENAI_GATEWAY_TOKEN",
}

func APIKeyEnvVar(provider string) string {
	return APIKeyEnvVars[provider]
}
