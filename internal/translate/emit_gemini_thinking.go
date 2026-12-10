package translate

import (
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"weave-os/router/internal/router"
)

func setGeminiForcedThinking(body []byte, thinking string) ([]byte, error) {
	const canonical, alias = "generationConfig", "generation_config"
	if config := gjson.GetBytes(body, alias); config.IsObject() && !gjson.GetBytes(body, canonical).Exists() {
		var err error
		body, err = sjson.DeleteBytes(body, alias)
		if err != nil {
			return nil, err
		}
		body, err = sjson.SetRawBytes(body, canonical, []byte(config.Raw))
		if err != nil {
			return nil, err
		}
	}
	body, err := sjson.DeleteBytes(body, canonical+".thinking_config")
	if err != nil {
		return nil, err
	}
	return sjson.SetRawBytes(body, canonical+".thinkingConfig", []byte(thinking))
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
