package translate

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const largeToolOutputBytes = 24 << 10

func largeToolOutputBody(filler, historical, toolSuffix string) []byte {
	output := strings.Repeat(filler, largeToolOutputBytes/len(filler)+1)
	var body strings.Builder
	body.WriteString(`{"model":"m","input":[{"role":"user","content":"` + historical + `"}`)
	for range 16 {
		body.WriteString(`,{"type":"function_call_output","call_id":"call_1","output":"` + output + `"}`)
	}
	body.WriteString(`,{"type":"function_call_output","call_id":"call_2","output":"` + toolSuffix + output + `"},{"role":"user","content":"follow-up"}]}`)
	return []byte(body.String())
}

func requireSameDirectiveCleanupWithoutScan(t *testing.T, body []byte) []byte {
	t.Helper()
	original := bytes.Clone(body)
	got, err := StripDirectivesFromResponsesInput(body, true)
	require.NoError(t, err)
	require.True(t, bytes.Equal(original, body))
	want, err := StripRouterCommandsFromResponsesInput(body)
	require.NoError(t, err)
	want, err = StripHistoricalCommandsFromResponsesInput(want, true)
	require.NoError(t, err)
	require.True(t, bytes.Equal(want, got))
	return got
}

func TestStripDirectivesFromLargeToolOutputs(t *testing.T) {
	for name, filler := range map[string]string{
		"code":              `import \"internal/translate/fm/radio.go\" // $HOME/rfc/9110\n`,
		"repeated slashes":  `////////`,
		"repeated dollars":  `$$$$/$$$`,
		"near misses":       `/fmt /rfc /models /unforce-models $fm_x /rf/ /rf.go /force-model.md `,
		"dense near misses": `/r/fm/$rfx/model/u `,
		"file listing":      `/workspace/router/internal/translate/format/models.go\n`,
		"escaped slashes":   `src\/fm\/a.go `,
		"unicode escapes":   `caf\u00e9 / $ `,
		"plain text":        `no markers in here at all. `,
	} {
		t.Run(name, func(t *testing.T) {
			clean := largeToolOutputBody(filler, "hello", "")
			assert.True(t, bytes.Equal(clean, requireSameDirectiveCleanupWithoutScan(t, clean)))

			dirty := largeToolOutputBody(filler, "/force-model gpt-5", `$fm gpt-5\n`)
			stripped := requireSameDirectiveCleanupWithoutScan(t, dirty)
			assert.NotContains(t, string(stripped), "/force-model gpt-5")
			assert.NotContains(t, string(stripped), "$fm gpt-5")
		})
	}
}

func TestBodyMayContainDirectiveSkipsPathsAndWords(t *testing.T) {
	for text, want := range map[string]bool{
		`src/fm/radio.go`:         false,
		`/rfc /fmt /models $fm_x`: false,
		`/rf.go /force-model.md`:  false,
		`a / b $ c // $$ /`:       false,
		`/`:                       false,
		`$`:                       false,
		`/f`:                      false,
		`/force-mode`:             false,
		`$weave-subagent`:         false,
		`/fm`:                     true,
		`//fm gpt-5`:              true,
		`$$rf`:                    true,
		`/rf+`:                    true,
		`/rf👍`:                    true,
		`$ufm`:                    true,
		`/unforce-model\n`:        true,
		`[$force-model](/x)`:      true,
		"`$rf`":                   true,
		`\/`:                      true,
		`\u0041`:                  true,
		`/model opus`:             true,
	} {
		assert.Equal(t, want, bodyMayContainDirective([]byte(text)), text)
		assert.Equal(t, want, bodyMayContainDirective([]byte(`{"input":"`+text+`"}`)), text)
	}
}

func TestBodyMayContainDirectiveFindsNamesAtEveryOffset(t *testing.T) {
	for text, want := range map[string]bool{
		`/fm x`:             true,
		`$rf`:               true,
		`//$$/ufm+`:         true,
		`\/`:                true,
		`\$`:                true,
		`/fm/`:              false,
		`/f`:                false,
		`/r/fm/$rfx/model/`: false,
		"\xaffm \xa4rf ":    false,
	} {
		for before := range 2 * wordBytes {
			for after := range 2 * wordBytes {
				body := strings.Repeat("x", before) + text + strings.Repeat(" ", after)
				assert.Equal(t, want, bodyMayContainDirective([]byte(body)), "%q", body)
			}
		}
	}
}

func TestStripDirectivesFromMalformedBodies(t *testing.T) {
	body := `{"input":[{"role":"user","content":"/fm gpt-5"},{"type":"function_call_output","output":"$rf good"},{"role":"user","content":"next"}]}`
	for end := range len(body) {
		requireSameDirectiveCleanupWithoutScan(t, []byte(body[:end]))
	}
	for _, input := range []string{`{"role":"user","content":"/fm gpt-5","0":1}`, `"/fm gpt-5"`, `null`} {
		object := []byte(`{"input":` + input + `}`)
		assert.Equal(t, string(object), string(requireSameDirectiveCleanupWithoutScan(t, object)))
	}
}

func TestContainsByUnderscoreMatchesContains(t *testing.T) {
	token := []byte("rs_router_")
	for _, filler := range []string{"", "x", "_", "rs_", "rs_router", "r_s_router_", strings.Repeat("_", 200), strings.Repeat("plain ", 200)} {
		for _, middle := range []string{"", "rs_router_", "rs_router", "s_router_"} {
			for _, end := range []string{"", "_", "rs", strings.Repeat("_", 200)} {
				body := []byte(filler + middle + end)
				assert.Equal(t, bytes.Contains(body, token), containsByUnderscore(body, token), "%q", body)
			}
		}
	}
}
