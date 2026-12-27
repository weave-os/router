package translate

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func toolResultHistory(results int) []byte {
	result := `{"role":"user","content":[{"tool_use_id":"toolu_1","type":"tool_result","content":"` + strings.Repeat(`line\t\"image\"\n`, 200) + `"}]}`
	return []byte(`{"model":"m","messages":[` + strings.Repeat(result+",", results-1) + result + `]}`)
}

// Image detection used to unescape every tool result to look for an image block.
func TestImageScanDoesNotDecodeToolResultText(t *testing.T) {
	body := toolResultHistory(200)
	allocations := testing.AllocsPerRun(5, func() {
		if anthropicImageCount(body) != 0 {
			t.Fatal("no image expected")
		}
	})
	assert.Less(t, allocations, 20.0, "allocations must not grow with the number of tool results")
}

func TestImageCountIsScannedOncePerBody(t *testing.T) {
	env, err := ParseAnthropic(toolResultHistory(20))
	require.NoError(t, err)
	require.Zero(t, env.ImageCount())
	assert.Zero(t, testing.AllocsPerRun(5, func() { env.ImageCount() }), "a second call must reuse the first scan")

	env.setBody([]byte(`{"messages":[{"role":"user","content":[{"type":"image","source":{"type":"url","url":"https://example.com/a.png"}}]}]}`))
	assert.Equal(t, 1, env.ImageCount(), "a rewritten body must be scanned again")
}

func TestImageScanFindsEscapedTypes(t *testing.T) {
	for name, body := range map[string]string{
		"plain":                `{"messages":[{"role":"user","content":[{"type":"image","source":{"data":"QUJD"}}]}]}`,
		"escaped value":        `{"messages":[{"role":"user","content":[{"type":"\u0069mage","source":{"data":"QUJD"}}]}]}`,
		"uppercase hex":        `{"messages":[{"role":"user","content":[{"type":"i\u006Dage","source":{"data":"QUJD"}}]}]}`,
		"after an ANSI escape": `{"messages":[{"role":"user","content":[{"type":"text","text":"\u001b[0m"},{"type":"im\u0061ge","source":{"data":"QUJD"}}]}]}`,
		"in a tool result":     `{"messages":[{"role":"user","content":[{"type":"tool_result","content":[{"type":"image","source":{"data":"QUJD"}}]}]}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			env, err := ParseAnthropic([]byte(body))
			require.NoError(t, err)
			assert.Equal(t, 1, env.ImageCount())
			bytes, count := env.base64ImageStats()
			assert.Equal(t, 4, bytes)
			assert.Equal(t, 1, count)
		})
	}
	for name, body := range map[string]string{
		"plain":         `{"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,QUJD"}}]}]}`,
		"escaped value": `{"messages":[{"role":"user","content":[{"type":"image\u005furl","image_url":{"url":"data:image/png;base64,QUJD"}}]}]}`,
	} {
		t.Run("chat "+name, func(t *testing.T) {
			env, err := ParseOpenAI([]byte(body))
			require.NoError(t, err)
			assert.Equal(t, 1, env.ImageCount())
			bytes, count := env.base64ImageStats()
			assert.Equal(t, 4, bytes)
			assert.Equal(t, 1, count)
		})
	}
}
