package translate

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"weave-os/router/internal/observability"

	lru "github.com/hashicorp/golang-lru/v2"
	"github.com/tidwall/gjson"
	"golang.org/x/sync/singleflight"
)

const geminiToolsCacheSize = 64

var geminiToolsCache, _ = lru.New[string, []byte](geminiToolsCacheSize)

var geminiToolsBuilds singleflight.Group

func geminiToolsFragmentCached(toolsRaw string) ([]byte, error) {
	sum := sha256.Sum256([]byte(toolsRaw))
	key := hex.EncodeToString(sum[:])
	if fragment, ok := geminiToolsCache.Get(key); ok {
		return fragment, nil
	}
	v, err, _ := geminiToolsBuilds.Do(key, func() (any, error) {
		if fragment, ok := geminiToolsCache.Get(key); ok {
			return fragment, nil
		}
		fragment, err := buildGeminiToolsFragment([]byte(toolsRaw))
		if err != nil {
			return nil, err
		}
		geminiToolsCache.Add(key, fragment)
		return fragment, nil
	})
	if err != nil {
		return nil, err
	}
	fragment, _ := v.([]byte)
	return fragment, nil
}

func buildGeminiToolsFragment(toolsRaw []byte) ([]byte, error) {
	tools := gjson.ParseBytes(toolsRaw)
	if !tools.IsArray() || tools.Get("#").Int() == 0 {
		return nil, nil
	}

	declarations := make([]any, 0, int(tools.Get("#").Int()))
	var emitErr error
	tools.ForEach(func(_, t gjson.Result) bool {
		fn := t.Get("function")
		if !fn.Exists() {
			return true
		}
		name := fn.Get("name").String()
		if name == "" {
			return true
		}
		declaration := map[string]any{"name": name}
		if desc := fn.Get("description"); desc.Exists() {
			declaration["description"] = desc.String()
		}
		if params := fn.Get("parameters"); params.Exists() {
			var schema any
			if err := json.Unmarshal([]byte(params.Raw), &schema); err != nil {
				emitErr = fmt.Errorf("function %q parameters: invalid JSON: %w", name, err)
				return false
			}
			clean, err := sanitizeSchemaForGemini(schema)
			if err != nil {
				observability.Get().Warn("Gemini tool schema is unrepresentable — emitting declaration without parameters", "tool_name", name, "err", err)
			} else {
				declaration["parameters"] = clean
			}
		}
		declarations = append(declarations, declaration)
		return true
	})
	if emitErr != nil {
		return nil, emitErr
	}
	deduped, err := dedupeGeminiDeclarations(declarations)
	if err != nil {
		return nil, err
	}
	if len(deduped) == 0 {
		return nil, nil
	}
	fragment, err := json.Marshal([]any{map[string]any{"functionDeclarations": deduped}})
	if err != nil {
		return nil, fmt.Errorf("marshal function declarations: %w", err)
	}
	return fragment, nil
}
