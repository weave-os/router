package translate

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/tidwall/gjson"
)

func mergeGeminiGenerationConfig(root gjson.Result, thinking string) ([]byte, error) {
	body, config := newJSONWriter(), newJSONWriter()
	body.Obj()
	config.Obj()
	seen := make(map[string]gjson.Result)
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
			name := geminiConfigFieldName(field.Str)
			if name == "thinkingConfig" {
				return true
			}
			if previous, ok := seen[name]; ok {
				if !geminiConfigValuesEqual(previous, setting) {
					err = ErrGeminiGenerationConfigAmbiguous
				}
				return err == nil
			}
			seen[name] = setting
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

func geminiConfigFieldName(name string) string {
	if !strings.ContainsRune(name, '_') {
		return name
	}
	var canonical strings.Builder
	canonical.Grow(len(name))
	upper := false
	for i := 0; i < len(name); i++ {
		ch := name[i]
		if ch == '_' {
			upper = true
			continue
		}
		if upper && ch >= 'a' && ch <= 'z' {
			ch -= 'a' - 'A'
		}
		canonical.WriteByte(ch)
		upper = false
	}
	return canonical.String()
}

func geminiConfigValuesEqual(left, right gjson.Result) bool {
	if left.Raw == right.Raw {
		return true
	}
	if left.Type != right.Type {
		return false
	}
	switch left.Type {
	case gjson.Number:
		return geminiJSONNumbersEqual(left.Raw, right.Raw)
	case gjson.String:
		return left.Str == right.Str
	case gjson.JSON:
		if left.IsArray() || right.IsArray() {
			return left.IsArray() && right.IsArray() && slices.EqualFunc(left.Array(), right.Array(), geminiConfigValuesEqual)
		}
		return maps.EqualFunc(left.Map(), right.Map(), geminiConfigValuesEqual)
	default:
		return true
	}
}

func geminiJSONNumbersEqual(left, right string) bool {
	if left == right {
		return true
	}
	leftDigits, leftScale, leftOK := geminiJSONDecimal(left)
	rightDigits, rightScale, rightOK := geminiJSONDecimal(right)
	return leftOK && rightOK && leftDigits == rightDigits && leftScale == rightScale
}

func geminiJSONDecimal(raw string) (digits string, scale int64, ok bool) {
	magnitude, negative := strings.CutPrefix(raw, "-")
	exponent := ""
	if i := strings.IndexAny(magnitude, "eE"); i >= 0 {
		magnitude, exponent = magnitude[:i], magnitude[i+1:]
	}
	whole, fraction, _ := strings.Cut(magnitude, ".")
	digits = strings.TrimLeft(whole+fraction, "0")
	if digits == "" {
		return "", 0, true
	}
	if exponent != "" {
		var err error
		scale, err = strconv.ParseInt(exponent, 10, 32)
		if err != nil {
			return "", 0, false
		}
	}
	significant := strings.TrimRight(digits, "0")
	scale += int64(len(digits) - len(significant) - len(fraction))
	if negative {
		significant = "-" + significant
	}
	return significant, scale, true
}
