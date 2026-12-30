package translate

import (
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func toolHistoryBody(turns, resultBytes int) []byte {
	var body strings.Builder
	body.WriteString(`{"model":"claude-sonnet-5-5","max_tokens":4096,"messages":[{"role":"user","content":"Fix the parser"}`)
	for turn := range turns {
		fmt.Fprintf(&body, `,{"role":"assistant","content":[{"type":"tool_use","id":"t%d","name":"Edit","input":{"file_path":"parser.go"}}]}`, turn)
		fmt.Fprintf(&body, `,{"role":"user","content":[{"type":"tool_result","tool_use_id":"t%d","content":"%s"}]}`, turn, strings.Repeat(`ok\n`, resultBytes/4))
	}
	body.WriteString(`]}`)
	return []byte(body.String())
}

func readToolSignals(env *RequestEnvelope) {
	env.ToolResultErrors()
	env.AssistantToolCallFilePaths()
	env.TrailingAssistantMonologue()
	env.AssistantToolCallOutcomes()
	env.LatestToolCallOutcomes()
	env.AssistantToolCallOutcomes()
}

func TestToolSignalsReadTheConversationOnce(t *testing.T) {
	env, err := ParseAnthropic(toolHistoryBody(32, 64<<10))
	require.NoError(t, err)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	readToolSignals(env)
	runtime.ReadMemStats(&after)

	allocated := after.TotalAlloc - before.TotalAlloc
	assert.Less(t, allocated, uint64(3*len(env.body)), "one read copies the messages once and decodes each tool result once")
}

func TestToolSignalsDoNotRetainTheConversation(t *testing.T) {
	env, err := ParseAnthropic(toolHistoryBody(32, 64<<10))
	require.NoError(t, err)
	heapInUse := func() int64 {
		runtime.GC()
		runtime.GC()
		var stats runtime.MemStats
		runtime.ReadMemStats(&stats)
		return int64(stats.HeapAlloc)
	}
	before := heapInUse()
	readToolSignals(env)

	assert.Less(t, heapInUse()-before, int64(len(env.body)/4), "the envelope lives as long as the response streams")
	runtime.KeepAlive(env)
}

func TestToolSignalsFollowABodyRewrite(t *testing.T) {
	env, err := ParseAnthropic(toolHistoryBody(2, 16))
	require.NoError(t, err)
	require.Equal(t, 2, env.ToolResultErrors().Total)

	env.setBody(toolHistoryBody(5, 16))

	assert.Equal(t, 5, env.ToolResultErrors().Total)
	assert.Len(t, env.AssistantToolCallOutcomes(), 5)
	assert.Equal(t, []ToolCallOutcome{{Name: "Edit", Resolved: true}}, env.LatestToolCallOutcomes())
}
