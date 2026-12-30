package jsonpath

import (
	"strconv"
	"strings"
)

type Type int

const (
	Null Type = iota
	False
	Number
	String
	True
	JSON
)

func (t Type) String() string {
	switch t {
	case Null:
		return "Null"
	case False:
		return "False"
	case Number:
		return "Number"
	case String:
		return "String"
	case True:
		return "True"
	case JSON:
		return "JSON"
	default:
		return ""
	}
}

type Result struct {
	Type  Type
	Raw   string
	Str   string
	Num   float64
	Index int
}

func (r Result) Exists() bool {
	return r.Type != Null || r.Raw != ""
}

func (r Result) IsObject() bool {
	return r.Type == JSON && r.Raw != "" && r.Raw[0] == '{'
}

func (r Result) IsArray() bool {
	return r.Type == JSON && r.Raw != "" && r.Raw[0] == '['
}

func (r Result) String() string {
	switch r.Type {
	case False:
		return "false"
	case True:
		return "true"
	case String:
		return r.Str
	case JSON:
		return r.Raw
	case Number:
		if integerText(r.Raw) {
			return r.Raw
		}
		return strconv.FormatFloat(r.Num, 'f', -1, 64)
	default:
		return ""
	}
}

func integerText(raw string) bool {
	if raw == "" {
		return false
	}
	return allDigits(strings.TrimPrefix(raw, "-"))
}

func allDigits(text string) bool {
	for i := range len(text) {
		if text[i] < '0' || text[i] > '9' {
			return false
		}
	}
	return true
}

func (r Result) Bool() bool {
	switch r.Type {
	case True:
		return true
	case String:
		value, _ := strconv.ParseBool(strings.ToLower(r.Str))
		return value
	case Number:
		return r.Num != 0
	default:
		return false
	}
}

func (r Result) Int() int64 {
	switch r.Type {
	case True:
		return 1
	case String:
		value, _ := wrappingInt(r.Str)
		return value
	case Number:
		const largestExact = 1<<53 - 1
		if r.Num >= -largestExact && r.Num <= largestExact {
			return int64(r.Num)
		}
		if value, ok := wrappingInt(r.Raw); ok {
			return value
		}
		return int64(r.Num)
	default:
		return 0
	}
}

func wrappingInt(text string) (int64, bool) {
	digits := strings.TrimPrefix(text, "-")
	value, ok := wrappingUint(digits)
	if len(digits) != len(text) {
		return -int64(value), ok
	}
	return int64(value), ok
}

func wrappingUint(text string) (uint64, bool) {
	if text == "" || !allDigits(text) {
		return 0, false
	}
	var value uint64
	for i := range len(text) {
		value = value*10 + uint64(text[i]-'0')
	}
	return value, true
}

func (r Result) Float() float64 {
	switch r.Type {
	case True:
		return 1
	case String:
		value, _ := strconv.ParseFloat(r.Str, 64)
		return value
	case Number:
		return r.Num
	default:
		return 0
	}
}
