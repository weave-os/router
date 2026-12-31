package translate

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestGeminiInlineImageBase64Parity(t *testing.T) {
	const block = geminiImageBase64Block
	prefix := strings.Repeat("AAAA", block/4-1)
	cases := []struct {
		name, data string
		valid      bool
	}{
		{"empty", "", true},
		{"only line breaks", strings.Repeat("\r\n", block), true},
		{"at block", prefix + "YQ==", true},
		{"before block incomplete", prefix + "YQ=", false},
		{"after block incomplete", prefix + "AAAAY", false},
		{"after block unpadded", prefix + "AAAAYQ", false},
		{"after block complete", prefix + "AAAA+/8=", true},
		{"padded interior block", prefix + "YQ==AAAA", false},
		{"padded interior block followed by line breaks", prefix + "YQ==\r\nAAAA", false},
		{"final padding exactly at block end with trailing line breaks", prefix + "YQ==\r\n\r\n", true},
		{"line break splits quantum across blocks", prefix + "\r\nYQ==", true},
		{"line break in interior block followed by another block", prefix + "\nA\rAAA" + prefix + "YQ==", true},
		{"line break splits padding", prefix + "YQ=\n=", true},
		{"padding in final block after valid prefixes", prefix + "AAAA" + prefix + "AAAAYWI=", true},
		{"noncanonical pad bits", prefix + "AAAAYR==", true},
		{"legacy stream falsely accepts padding before data", strings.Repeat("AAAA", 255) + "YQ==AAAA", false},
		{"URL-safe character", prefix + "AAAA-w==", false},
		{"tab is not a line break", prefix + "AAAA\tYQ==", false},
		{"space is not a line break", prefix + "YQ== ", false},
		{"invalid byte at start", "\xffAAA" + prefix + "YQ==", false},
		{"NUL at end", prefix + "AAAAYQ=\x00", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := base64.StdEncoding.DecodeString(tc.data); (err == nil) != tc.valid {
				t.Fatalf("incorrect legacy expectation: got %v, want valid=%t", err, tc.valid)
			}
			if got := validGeminiInlineImageBase64(tc.data); got != tc.valid {
				t.Errorf("valid=%t, want %t", got, tc.valid)
			}
		})
	}
}

func FuzzGeminiInlineImageBase64Parity(f *testing.F) {
	for _, prefix := range []uint16{0, 255, 256, 2047, 2048, 4095, 4096} {
		for _, tail := range []string{"YQ==", "YWI=", "YR==", "YQ==AAAA", "YQ==\r\n", "YQ==\r\nAAAA", "YQ=\r\n=", "\r\nYQ==", "YQ=", "YQ", "-w==", "YQ=\x00", "\tAAAA", "\xffAAA"} {
			f.Add(prefix, tail)
		}
	}
	f.Fuzz(func(t *testing.T, quanta uint16, tail string) {
		data := strings.Repeat("AAAA", int(quanta)%8192) + tail
		_, err := base64.StdEncoding.DecodeString(data)
		if got, want := validGeminiInlineImageBase64(data), err == nil; got != want {
			t.Errorf("prefix quanta=%d, data length=%d: valid=%t, legacy valid=%t", int(quanta)%8192, len(data), got, want)
		}
	})
}
