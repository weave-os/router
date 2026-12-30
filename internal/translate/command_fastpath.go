package translate

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math/bits"
)

const (
	wordBytes    = 8
	everyByte    = 0x0101010101010101
	everyLowBits = 0x7f * everyByte

	minMissesBeforeFullSearch = 4
	bodyBytesPerAllowedMiss   = 16
)

var (
	routerReasoningPrefixBytes        = []byte(routerReasoningItemIDPrefix + "_")
	geminiSignatureCarrierPrefixBytes = []byte(geminiSignatureCarrierIDPrefix + "_")
	routerCommandKeyBytes             = []byte("router_command")
	commandReferencePrefixBytes       = []byte("[weave-router-command-v")

	directiveNamesByLetters = buildDirectiveNamesByLetters()
	continuesPathOrWord     = buildContinuesPathOrWord()
)

func buildDirectiveNamesByLetters() [26][26][]string {
	names := []string{"model"}
	for _, directive := range routerDirectives {
		names = append(names, directive.names...)
	}
	var byLetters [26][26][]string
	for _, name := range names {
		sameLetters := &byLetters[name[0]-'a'][name[1]-'a']
		*sameLetters = append(*sameLetters, name)
	}
	return byLetters
}

func StripDirectivesFromResponsesInput(body []byte, supportsSubagents bool) ([]byte, error) {
	if !bodyMayContainDirective(body) {
		return body, nil
	}
	stripped, err := StripRouterCommandsFromResponsesInput(body)
	if err != nil {
		return nil, fmt.Errorf("strip Responses router command: %w", err)
	}
	return StripHistoricalCommandsFromResponsesInput(stripped, supportsSubagents)
}

func bodyMayContainDirective(body []byte) bool {
	return bytes.Contains(body, jsonUnicodeEscapeBytes) || sigilMayStartDirective(body)
}

func sigilMayStartDirective(body []byte) bool {
	if len(body) < wordBytes {
		body = append(bytes.Clone(body), make([]byte, wordBytes)...)
	}
	for start := 0; start < len(body); start += wordBytes {
		start = min(start, len(body)-wordBytes)
		word := binary.LittleEndian.Uint64(body[start:])
		sigils := markBytes(word, '/') | markBytes(word, '$')
		if sigils == 0 {
			continue
		}
		afterBackslash := markBytes(word, '\\') << wordBytes
		if start > 0 && body[start-1] == '\\' {
			afterBackslash |= 1 << (wordBytes - 1)
		}
		if sigils&afterBackslash != 0 {
			return true
		}
		beforeSigil := sigils >> wordBytes
		for rest := sigils &^ beforeSigil; rest != 0; rest &= rest - 1 {
			at := start + bits.TrailingZeros64(rest)/wordBytes + 1
			if at+1 >= len(body) {
				break
			}
			first, second := body[at]-'a', body[at+1]-'a'
			if first >= 26 || second >= 26 {
				continue
			}
			if names := directiveNamesByLetters[first][second]; len(names) > 0 && startsWithAnyName(body[at:], names) {
				return true
			}
		}
	}
	return false
}

func markBytes(word uint64, want byte) uint64 {
	differs := word ^ uint64(want)*everyByte
	return ^((differs&everyLowBits + everyLowBits) | differs | everyLowBits)
}

func startsWithAnyName(text []byte, names []string) bool {
	for _, name := range names {
		if len(text) < len(name) || len(text) > len(name) && continuesPathOrWord[text[len(name)]] {
			continue
		}
		if string(text[:len(name)]) == name {
			return true
		}
	}
	return false
}

func buildContinuesPathOrWord() [256]bool {
	var continues [256]bool
	for _, c := range []byte("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_/.") {
		continues[c] = true
	}
	return continues
}

func bodyMayContainRouterReasoning(body []byte) bool {
	return containsByUnderscore(body, routerReasoningPrefixBytes) ||
		containsByUnderscore(body, geminiSignatureCarrierPrefixBytes) ||
		bytes.Contains(body, jsonUnicodeEscapeBytes)
}

func bodyMayContainCommandOutcome(body []byte) bool {
	return containsByUnderscore(body, routerCommandKeyBytes) ||
		bytes.Contains(body, commandReferencePrefixBytes) ||
		bytes.Contains(body, jsonUnicodeEscapeBytes)
}

func containsByUnderscore(body, token []byte) bool {
	offset := bytes.IndexByte(token, '_')
	misses := 0
	for i := offset; i < len(body); i++ {
		next := bytes.IndexByte(body[i:], '_')
		if next < 0 {
			return false
		}
		i += next
		if bytes.HasPrefix(body[i-offset:], token) {
			return true
		}
		misses++
		if misses > minMissesBeforeFullSearch+i/bodyBytesPerAllowedMiss {
			return bytes.Contains(body[i-offset+1:], token)
		}
	}
	return false
}
