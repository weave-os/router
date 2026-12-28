package translate

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"weave-os/router/internal/jsonpath"
)

func (e *RequestEnvelope) ToolConfigurationSHA256() string {
	if e == nil {
		return sha256String("")
	}
	raw := jsonpath.GetBytes(e.body, "tools").Raw
	canonical, err := canonicalizeJSON(json.RawMessage(raw))
	if err != nil {
		return sha256String(raw)
	}
	return sha256Bytes(canonical)
}

func (e *RequestEnvelope) ReasoningConfigurationSHA256() string {
	if e == nil {
		return sha256String("")
	}
	intent := e.ReasoningIntent()
	payload := struct {
		BudgetTokens int64  `json:"budget_tokens"`
		Explicit     bool   `json:"explicit"`
		Kind         string `json:"kind"`
		Level        string `json:"level"`
	}{
		BudgetTokens: intent.BudgetTokens,
		Explicit:     intent.Explicit,
		Kind:         string(intent.Kind),
		Level:        intent.Level,
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		panic("marshal reasoning configuration: " + err.Error())
	}
	return sha256Bytes(encoded)
}

func sha256String(value string) string {
	return sha256Bytes([]byte(value))
}

func sha256Bytes(value []byte) string {
	sum := sha256.Sum256(value)
	return hex.EncodeToString(sum[:])
}
