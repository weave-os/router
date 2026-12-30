package translate

import (
	"encoding/base64"
	"strings"
)

const geminiImageBase64Block = 8 * 1024

func validGeminiInlineImageBase64(data string) bool {
	encoding := base64.StdEncoding
	if len(data) <= geminiImageBase64Block {
		_, err := encoding.DecodeString(data)
		return err == nil
	}

	var scratch [geminiImageBase64Block / 4 * 3]byte
	for len(data) > geminiImageBase64Block {
		block := data[:geminiImageBase64Block]
		n, err := encoding.Decode(scratch[:], []byte(block))
		if err == nil && n == len(scratch) {
			data = data[geminiImageBase64Block:]
			continue
		}
		if strings.ContainsAny(block, "\r\n") {
			_, err := encoding.DecodeString(data)
			return err == nil
		}
		return err == nil && strings.Trim(data[geminiImageBase64Block:], "\r\n") == ""
	}
	_, err := encoding.Decode(scratch[:], []byte(data))
	return err == nil
}
