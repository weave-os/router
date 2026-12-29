package translate

import (
	"bytes"
	"testing"

	"weave-os/router/internal/jsonpath"
)

const anthropicToolsRawSample = `[
	{"name":"read_file","description":"Read a file.","input_schema":{"type":"object","properties":{"path":{"type":"string","pattern":"^[a-z]"},"options":{"type":"object","properties":{"depth":{"type":"integer","minimum":1,"maximum":10},"encoding":{"type":"string","enum":["utf-8","base64"]}},"required":["depth"]}},"required":["path"],"$defs":{"id":{"type":"string"}}}},
	{"name":"search tree","description":"Search the tree.","input_schema":{"type":"object","properties":{"targets":{"type":"array","items":{"type":"object","properties":{"id":{"$ref":"#/$defs/id"}},"required":["id"]}},"comment":{"anyOf":[{"type":"string"},{"type":"null"}]}},"required":["targets"],"$defs":{"id":{"type":"string"}}}},
	{"type":"web_search_20250305","name":"web_search","allowed_domains":[]}
]`

func TestTranslatedToolsCacheMatchesUncachedBuild(t *testing.T) {
	builders := map[string]func(jsonpath.Result) ([]byte, error){
		"anthropic-openai": buildOpenAIToolsFromAnthropic,
		"anthropic-gemini": buildGeminiToolsFragmentFromAnthropic,
	}
	for target, build := range builders {
		fresh, err := build(jsonpath.Parse(anthropicToolsRawSample))
		if err != nil {
			t.Fatalf("%s uncached build: %v", target, err)
		}
		cached, err := cachedToolsFragment(target, anthropicToolsRawSample, build)
		if err != nil {
			t.Fatalf("%s initial lookup: %v", target, err)
		}
		if len(fresh) == 0 || !bytes.Equal(cached, fresh) {
			t.Fatalf("%s cached fragment differs: cached=%s fresh=%s", target, cached, fresh)
		}
		warm, err := cachedToolsFragment(target, anthropicToolsRawSample, func(jsonpath.Result) ([]byte, error) {
			t.Errorf("%s warm lookup rebuilt the fragment", target)
			return nil, nil
		})
		if err != nil || !bytes.Equal(warm, fresh) {
			t.Fatalf("%s warm fragment differs: warm=%s fresh=%s err=%v", target, warm, fresh, err)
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
	tools := jsonpath.Parse(anthropicToolsRawSample)
	first, changed, err := sanitizeAnthropicToolSchemasRaw(tools)
	if err != nil || !changed {
		t.Fatalf("first: changed=%v err=%v", changed, err)
	}
	second, _, err := sanitizeAnthropicToolSchemasRaw(tools)
	if err != nil || first != second {
		t.Fatalf("cached sanitize differs: %s vs %s (err %v)", first, second, err)
	}
}

func TestTranslatedToolsCacheBuildsOncePerToolSet(t *testing.T) {
	toolsRaw := `[{"name":"builds_once","input_schema":{"type":"object"}}]`
	builds := 0
	build := func(jsonpath.Result) ([]byte, error) {
		builds++
		return []byte(`[{"name":"builds_once"}]`), nil
	}
	for range 3 {
		if _, err := cachedToolsFragment("test-builds-once", toolsRaw, build); err != nil {
			t.Fatal(err)
		}
	}
	if builds != 1 {
		t.Fatalf("builder ran %d times for one tool set, want 1", builds)
	}
}

func TestTranslatedToolsCacheSkipsOversizedFragments(t *testing.T) {
	toolsRaw := `[{"name":"oversized","input_schema":{"type":"object"}}]`
	builds := 0
	build := func(jsonpath.Result) ([]byte, error) {
		builds++
		return bytes.Repeat([]byte("x"), maxCachedToolsFragmentBytes+1), nil
	}
	for range 2 {
		fragment, err := cachedToolsFragment("test-oversized", toolsRaw, build)
		if err != nil {
			t.Fatal(err)
		}
		if len(fragment) != maxCachedToolsFragmentBytes+1 {
			t.Fatalf("fragment length = %d", len(fragment))
		}
	}
	if builds != 2 {
		t.Fatalf("oversized fragment was retained: builder ran %d times, want 2", builds)
	}
}
