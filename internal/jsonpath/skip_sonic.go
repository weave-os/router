//go:build (amd64 || arm64) && !go1.28 && !race

package jsonpath

import "github.com/bytedance/sonic/decoder"

func skipString(json string, open int) (int, bool) {
	start, size := decoder.Skip(readOnlyBytes(json[open:]))
	end := open + size - 1
	if start != 0 || end <= open || end >= len(json) || json[end] != '"' || escapedAt(json, open, end) {
		return 0, false
	}
	return end, true
}
