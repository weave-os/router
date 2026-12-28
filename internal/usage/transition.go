package usage

import (
	"github.com/tidwall/gjson"

	"weave-os/router/internal/jsonpath"
)

func ParseAnthropic[R gjson.Result | jsonpath.Result](object R) Facts {
	return parseAnthropic(pathResult(object))
}

func ParseOpenAI[R gjson.Result | jsonpath.Result](object R) Facts {
	return parseOpenAI(pathResult(object))
}

func ParseGemini[R gjson.Result | jsonpath.Result](object R) Facts {
	return parseGemini(pathResult(object))
}

func pathResult(object any) jsonpath.Result {
	if parsed, ok := object.(gjson.Result); ok {
		return jsonpath.Parse(parsed.Raw)
	}
	result, _ := object.(jsonpath.Result)
	return result
}
