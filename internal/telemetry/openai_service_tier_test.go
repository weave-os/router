package telemetry

import (
	"testing"

	"weave-os/router/internal/providers"
	"weave-os/router/internal/usage"

	"github.com/stretchr/testify/assert"
	"github.com/tidwall/gjson"
)

func TestOpenAIServiceTierAcrossChunks(t *testing.T) {
	extractor := NewUsageExtractor(providers.ProviderOpenAI)
	extractor.Consume([]byte("data: " + `{"service_tier":"fast","usage":null}` + "\n\n"))
	assert.False(t, extractor.UsageFacts().Present)
	extractor.Consume([]byte("data: " + `{"service_tier":"auto","usage":{"prompt_tokens":100}}` + "\n\n"))
	assert.Equal(t, "fast", string(extractor.Speed()))
	extractor.Consume([]byte("data: " + `{"service_tier":"default","usage":{"completion_tokens":10}}` + "\n\n"))
	assert.Equal(t, "standard", string(extractor.Speed()))
	in, out := extractor.Tokens()
	assert.Equal(t, 100, in)
	assert.Equal(t, 10, out)
}

func TestOpenAIJSONServiceTierWithoutTokenUsage(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       usage.Speed
	}{
		{"omitted usage", `{"service_tier":"default"}`, usage.SpeedStandard},
		{"null usage", `{"service_tier":"priority","usage":null}`, usage.SpeedFast},
		{"unknown tier", `{"service_tier":"auto","usage":null}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			extractor := NewUsageExtractor(providers.ProviderOpenAI)
			extractor.Consume([]byte(tc.body))
			assert.Equal(t, usage.Facts{Speed: tc.want, SpeedReported: tc.want != ""}, extractor.UsageFacts())
		})
	}
}

func TestTranslatedGatewayUsageIgnoresOpenAITier(t *testing.T) {
	extractor := NewUsageExtractor(providers.ProviderOpenAIGateway)
	response := gjson.Parse(`{"service_tier":"priority","usage":{"prompt_tokens":100}}`)
	extractor.RecordProviderUsage(usage.ParseOpenAIWithTier(response.Get("usage"), response.Get("service_tier")))
	assert.False(t, extractor.UsageFacts().SpeedReported)
	assert.Empty(t, extractor.Speed())
	assert.Equal(t, usage.Reported(100), extractor.UsageFacts().Input)
}

func TestOpenAIServiceTierOnlyAppliesToFirstParty(t *testing.T) {
	for _, tc := range []struct{ provider, tier, want string }{
		{providers.ProviderOpenAI, "priority", "fast"},
		{providers.ProviderOpenAI, "flex", ""},
		{providers.ProviderOpenAIGateway, "priority", ""},
		{providers.ProviderOpenRouter, "default", ""},
	} {
		extractor := NewUsageExtractor(tc.provider)
		extractor.Consume([]byte(`data: {"type":"response.completed","response":{"service_tier":"` + tc.tier + `","usage":{"output_tokens":25}}}` + "\n\n"))
		assert.Equal(t, tc.want, string(extractor.Speed()), tc.provider)
		_, out := extractor.Tokens()
		assert.Equal(t, 25, out)
	}
}
