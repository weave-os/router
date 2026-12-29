package jsonpath

import (
	"strings"
	"unsafe"
)

func readOnlyString(b []byte) string {
	return unsafe.String(unsafe.SliceData(b), len(b))
}

func readOnlyBytes(s string) []byte {
	return unsafe.Slice(unsafe.StringData(s), len(s))
}

func detach(r Result) Result {
	raw := strings.Clone(r.Raw)
	if r.Type == String && len(r.Str) == len(raw)-2 {
		r.Str = raw[1 : len(raw)-1]
	}
	r.Raw = raw
	return r
}
