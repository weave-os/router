package translate

import "github.com/tidwall/gjson"

func (e *RequestEnvelope) AnthropicField(name string) []byte {
	if e == nil || e.format != FormatAnthropic {
		return nil
	}
	field := gjson.GetBytes(e.body, gjson.Escape(name))
	if !field.Exists() {
		return nil
	}
	return []byte(field.Raw)
}
