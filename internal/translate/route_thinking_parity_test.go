package translate_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"weave-os/router/internal/router"
	"weave-os/router/internal/translate"
)

func TestRouteThinkingOffMatchesTheServedAnthropicBody(t *testing.T) {
	servedThinking := map[string]router.RouteThinkingType{
		"between_tools": router.RouteThinkingBetweenTools,
		"disabled":      router.RouteThinkingDisabled,
		"adaptive":      router.RouteThinkingDefault,
	}
	for _, model := range []string{"claude-opus-5-6", "claude-sonnet-5-6", "claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5"} {
		for _, effort := range []string{"", "medium", "high"} {
			body := `{"model":"` + model + `","max_tokens":16,"thinking":{"type":"disabled"},"messages":[{"role":"user","content":"hi"}]}`
			if effort != "" {
				body = `{"model":"` + model + `","max_tokens":16,"thinking":{"type":"disabled"},"output_config":{"effort":"` + effort + `"},"messages":[{"role":"user","content":"hi"}]}`
			}
			envelope, err := translate.ParseAnthropic([]byte(body))
			require.NoError(t, err)
			caps := router.Lookup(model)
			prepared, err := envelope.PrepareAnthropicVerbatim(http.Header{}, translate.EmitOptions{TargetModel: model, Capabilities: caps})
			require.NoError(t, err)

			thinking, routeEffort := router.RouteThinkingOff(caps, true, effort)

			assert.Equal(t, servedThinking[gjson.GetBytes(prepared.Body, "thinking.type").String()], thinking, model+" "+effort)
			assert.Equal(t, gjson.GetBytes(prepared.Body, "output_config.effort").String(), routeEffort, model+" "+effort)
		}
	}
}
