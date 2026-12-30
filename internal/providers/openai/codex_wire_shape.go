package openai

import (
	"fmt"

	"weave-os/router/internal/jsonpath"
)

var codexUnsupportedParams = []string{
	"max_output_tokens", "temperature", "top_p", "metadata", "service_tier", "truncation",
}

type codexInputText struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type codexInputMessage struct {
	Type    string           `json:"type"`
	Role    string           `json:"role"`
	Content []codexInputText `json:"content"`
}

func codexDispatchBody(body []byte) (shaped []byte, collectForcedStream bool, err error) {
	shaped, err = codexBackendBody(body)
	if err != nil {
		return nil, false, fmt.Errorf("shape Codex body: %w", err)
	}
	if jsonpath.GetBytes(shaped, "stream").Bool() {
		return shaped, false, nil
	}
	streamed, err := jsonpath.SetBytes(shaped, "stream", true)
	if err != nil {
		return nil, false, fmt.Errorf("force Codex stream: %w", err)
	}
	return streamed, true, nil
}

func codexBackendBody(body []byte) ([]byte, error) {
	body = stripCodexUnsupportedParams(body)
	body, err := wrapCodexStringInput(body)
	if err != nil {
		return nil, fmt.Errorf("wrap Codex string input: %w", err)
	}
	if body, err = disableCodexStore(body); err != nil {
		return nil, fmt.Errorf("disable Codex store: %w", err)
	}
	if body, err = demoteCodexSystemItems(body); err != nil {
		return nil, fmt.Errorf("demote Codex system items: %w", err)
	}
	return body, nil
}

func stripCodexUnsupportedParams(body []byte) []byte {
	for _, key := range codexUnsupportedParams {
		if !jsonpath.GetBytes(body, key).Exists() {
			continue
		}
		out, err := jsonpath.DeleteBytes(body, key)
		if err != nil {
			continue
		}
		body = out
	}
	return body
}

func wrapCodexStringInput(body []byte) ([]byte, error) {
	input := jsonpath.GetBytes(body, "input")
	if input.Type != jsonpath.String {
		return body, nil
	}
	message := codexInputMessage{
		Type:    "message",
		Role:    "user",
		Content: []codexInputText{{Type: "input_text", Text: input.Str}},
	}
	return jsonpath.SetBytes(body, "input", []codexInputMessage{message})
}

func disableCodexStore(body []byte) ([]byte, error) {
	if jsonpath.GetBytes(body, "store").Type == jsonpath.False {
		return body, nil
	}
	return jsonpath.SetBytes(body, "store", false)
}

func demoteCodexSystemItems(body []byte) ([]byte, error) {
	input := jsonpath.GetBytes(body, "input")
	var systemRoles []jsonpath.Result
	for _, item := range input.Array() {
		if role := item.Get("role"); role.Str == "system" {
			systemRoles = append(systemRoles, role)
		}
	}
	if len(systemRoles) == 0 {
		return body, nil
	}
	if !input.IsArray() || !jsonpath.ValidBytes(body) {
		return demoteCodexSystemItemsByPath(body, input)
	}
	demoted := make([]byte, 0, len(body)+len(systemRoles)*len(`"developer"`))
	copied := 0
	for _, role := range systemRoles {
		demoted = append(demoted, body[copied:role.Index]...)
		demoted = append(demoted, `"developer"`...)
		copied = role.Index + len(role.Raw)
	}
	return append(demoted, body[copied:]...), nil
}

func demoteCodexSystemItemsByPath(body []byte, input jsonpath.Result) ([]byte, error) {
	for i, item := range input.Array() {
		if item.Get("role").Str != "system" {
			continue
		}
		out, err := jsonpath.SetBytes(body, fmt.Sprintf("input.%d.role", i), "developer")
		if err != nil {
			return nil, err
		}
		body = out
	}
	return body, nil
}
