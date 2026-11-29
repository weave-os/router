package translate

import (
	"bytes"
	"strings"

	"github.com/tidwall/gjson"
)

const batchOverrideThreshold = 32 << 10

type EmitOverrides struct {
	Model                            string
	DeleteKeys                       []string
	SetMaxCompletionTokens           *int64
	ClampMaxTokensKey                string
	ClampMaxTokensValue              int64
	ClampMaxCompTokensValue          int64
	DefaultMaxTokensKey              string
	DefaultMaxTokensValue            int64
	InjectStreamUsage                bool
	StripThinkingBlocks              bool
	StripUnsignedThinkingBlocks      bool
	StripForeignSignedThinkingBlocks bool
	SanitizeToolUseIDs               bool
	StripThoughtSignature            bool
	SanitizeAnthropicToolSchemas     bool
	RewriteThinkingAdaptive          bool
	OutputConfigEffort               string
	FloorMaxTokensValue              int64
	ForceOutputConfigEffort          string
	StripOutputConfigFormat          bool
	ClampEffortXhighTo               string
	DowngradeForcedToolChoice        bool
}

func applyMetadataOverrides(body []byte, ov EmitOverrides) ([]byte, error) {
	if len(body) < batchOverrideThreshold || !multipleMetadataEdits(ov) || !metadataPathsOnly(ov) {
		return editMetadata(body, ov)
	}
	history := gjson.GetBytes(body, "messages")
	if !history.IsArray() || len(history.Raw) < len(body)/2 {
		return editMetadata(body, ov)
	}
	start, end := history.Index, history.Index+len(history.Raw)
	shell := make([]byte, 0, len(body)-(end-start)+2)
	shell = append(shell, body[:start]...)
	shell = append(shell, '[', ']')
	shell = append(shell, body[end:]...)
	edited, err := editMetadata(shell, ov)
	if err != nil {
		return nil, err
	}
	if bytes.Equal(edited, shell) {
		return body, nil
	}
	slot := gjson.GetBytes(edited, "messages")
	if slot.Raw != "[]" {
		return editMetadata(body, ov)
	}
	out := make([]byte, 0, len(edited)-2+end-start)
	out = append(out, edited[:slot.Index]...)
	out = append(out, body[start:end]...)
	return append(out, edited[slot.Index+2:]...), nil
}

func multipleMetadataEdits(ov EmitOverrides) bool {
	n := len(ov.DeleteKeys)
	for _, edit := range [...]bool{ov.Model != "", ov.SetMaxCompletionTokens != nil, ov.FloorMaxTokensValue > 0, ov.ClampMaxTokensValue > 0, ov.ClampMaxCompTokensValue > 0, ov.DefaultMaxTokensValue > 0, ov.InjectStreamUsage, ov.RewriteThinkingAdaptive, ov.ClampEffortXhighTo != "", ov.ForceOutputConfigEffort != "", ov.DowngradeForcedToolChoice, ov.StripOutputConfigFormat} {
		if edit {
			n++
		}
	}
	return n > 1
}

func metadataPathsOnly(ov EmitOverrides) bool {
	for _, path := range ov.DeleteKeys {
		if !independentMetadataPath(path) {
			return false
		}
	}
	return independentMetadataPath(ov.ClampMaxTokensKey) && independentMetadataPath(ov.DefaultMaxTokensKey)
}

func independentMetadataPath(path string) bool {
	if path == "" {
		return true
	}
	root, _, _ := strings.Cut(path, ".")
	if root == "" || root == "messages" {
		return false
	}
	for _, c := range root {
		if !(c >= 'a' && c <= 'z' || c == '_') {
			return false
		}
	}
	return true
}
