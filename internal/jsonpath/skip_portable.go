//go:build (!amd64 && !arm64) || go1.28 || race

package jsonpath

func skipString(string, int) (int, bool) {
	return 0, false
}
