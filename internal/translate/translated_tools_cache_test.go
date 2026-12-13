package translate

import (
	"bytes"
	"testing"

	"github.com/tidwall/gjson"
)

const anthropicToolsRawSample = `[
	{"name":"read_file","description":"Read a file.","input_schema":{"type":"object","properties":{"path":{"type":"string","pattern":"^[a-z]"},"options":{"type":"object","properties":{"depth":{"type":"integer","minimum":1,"maximum":10},"encoding":{"type":"string","enum":["utf-8","base64"]}},"required":["depth"]}},"required":["path"],"$defs":{"id":{"type":"string"}}}},
	{"name":"search tree","description":"Search the tree.","input_schema":{"type":"object","properties":{"targets":{"type":"array","items":{"type":"object","properties":{"id":{"$ref":"#/$defs/id"}},"required":["id"]}},"comment":{"anyOf":[{"type":"string"},{"type":"null"}]}},"required":["targets"],"$defs":{"id":{"type":"string"}}}},
	{"type":"web_search_20250305","name":"web_search","allowed_domains":[]}
]`

func TestTranslatedToolsCacheMatchesUncachedBuild(t *testing.T) {
	builders := map[string]func(gjson.Result) ([]byte, error){
		"anthropic-openai": buildOpenAIToolsFromAnthropic,
		"anthropic-gemini": buildGeminiToolsFragmentFromAnthropic,
	}
	for target, build := range builders {
		fresh, err := build(gjson.Parse(anthropicToolsRawSample))
		if err != nil {
			t.Fatalf("%s uncached build: %v", target, err)
		}
		for range 2 {
			cached, err := cachedToolsFragment(target, anthropicToolsRawSample, build)
			if err != nil {
				t.Fatalf("%s cached build: %v", target, err)
			}
			if len(fresh) == 0 || !bytes.Equal(cached, fresh) {
				t.Fatalf("%s cached fragment differs: cached=%s fresh=%s", target, cached, fresh)
			}
		}
	}
}

func TestTranslatedToolsCacheSeparatesTargets(t *testing.T) {
	openAI, err := cachedToolsFragment("anthropic-openai", anthropicToolsRawSample, buildOpenAIToolsFromAnthropic)
	if err != nil {
		t.Fatal(err)
	}
	gemini, err := cachedToolsFragment("anthropic-gemini", anthropicToolsRawSample, buildGeminiToolsFragmentFromAnthropic)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(openAI, gemini) {
		t.Fatalf("targets sharing a tools block must not share a cache entry: %s", openAI)
	}
}

func TestSanitizeAnthropicToolSchemasRawCached(t *testing.T) {
	tools := gjson.Parse(anthropicToolsRawSample)
	first, changed, err := sanitizeAnthropicToolSchemasRaw(tools)
	if err != nil || !changed {
		t.Fatalf("first: changed=%v err=%v", changed, err)
	}
	second, _, err := sanitizeAnthropicToolSchemasRaw(tools)
	if err != nil || first != second {
		t.Fatalf("cached sanitize differs: %s vs %s (err %v)", first, second, err)
	}
}
