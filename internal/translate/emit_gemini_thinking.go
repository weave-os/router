package translate

import (
	"errors"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"weave-os/router/internal/router"
)

var ErrGeminiGenerationConfigAmbiguous = errors.New("ambiguous Gemini generation config")

func setGeminiForcedThinking(body []byte, thinking string) ([]byte, error) {
	if gjson.GetBytes(body, "generation_config").Exists() {
		return mergeGeminiGenerationConfig(gjson.ParseBytes(body), thinking)
	}
	body, err := sjson.DeleteBytes(body, "generationConfig.thinking_config")
	if err != nil {
		return nil, err
	}
	return sjson.SetRawBytes(body, "generationConfig.thinkingConfig", []byte(thinking))
}

func mergeGeminiGenerationConfig(root gjson.Result, thinking string) ([]byte, error) {
	body, config := newJSONWriter(), newJSONWriter()
	body.Obj()
	config.Obj()
	seen := make(map[string]string)
	var err error
	root.ForEach(func(key, value gjson.Result) bool {
		if key.Str != "generationConfig" && key.Str != "generation_config" {
			body.Key(key.Str)
			body.Raw(value.Raw)
			return true
		}
		if value.Type == gjson.Null {
			return true
		}
		if !value.IsObject() {
			err = ErrGeminiGenerationConfigAmbiguous
			return false
		}
		value.ForEach(func(field, setting gjson.Result) bool {
			name := field.Str
			switch name {
			case "thinkingConfig", "thinking_config":
				return true
			case "candidate_count":
				name = "candidateCount"
			}
			if previous, ok := seen[name]; ok {
				if previous != setting.Raw {
					err = ErrGeminiGenerationConfigAmbiguous
				}
				return err == nil
			}
			seen[name] = setting.Raw
			config.Key(field.Str)
			config.Raw(setting.Raw)
			return true
		})
		return err == nil
	})
	if err != nil {
		return nil, err
	}
	config.Key("thinkingConfig")
	config.Raw(thinking)
	config.EndObj()
	body.Key("generationConfig")
	body.RawBytes(config.Bytes())
	body.EndObj()
	return body.Bytes(), nil
}

func thinkingConfigRaw(effort, model string) string {
	if usesGemini3Contract(model) {
		var level string
		switch effort {
		case "low", "medium", "high":
			level = effort
		case "max", "xhigh":
			level = "high"
			if router.Lookup(model).Supports(router.CapXhighEffort) {
				level = "xhigh"
			}
		default:
			return ""
		}
		fw := newJSONWriter()
		fw.Obj()
		fw.Key("thinkingLevel")
		fw.Str(level)
		fw.EndObj()
		return string(fw.Bytes())
	}

	var budget int64
	switch effort {
	case "none":
		budget = 0
	case "low":
		budget = 1024
	case "medium":
		budget = 8192
	case "high", "max", "xhigh":
		budget = 24576
	default:
		return ""
	}
	fw := newJSONWriter()
	fw.Obj()
	fw.Key("thinkingBudget")
	fw.Int(budget)
	fw.EndObj()
	return string(fw.Bytes())
}
