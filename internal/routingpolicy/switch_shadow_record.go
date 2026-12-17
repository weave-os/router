package routingpolicy

import (
	"bytes"
	"encoding/json"
	"errors"
	"time"
)

const switchShadowMessage = "router.switch_shadow"

var (
	ErrSwitchShadowIncomplete = errors.New("switch shadow line is missing its time, session, pick or served model")
	ErrSwitchShadowCorrupt    = errors.New("switch shadow line is not valid JSON")
)

type SwitchShadowRecord struct {
	Time                 time.Time `json:"time"`
	RequestID            string    `json:"request_id"`
	InstallationID       string    `json:"installation_id"`
	SessionKey           string    `json:"session_key"`
	Role                 string    `json:"role"`
	CurrentModel         string    `json:"current_model"`
	FreshModel           string    `json:"fresh_model"`
	ServedModel          string    `json:"served_model"`
	CacheCold            bool      `json:"cache_cold"`
	PrefixBroken         bool      `json:"prefix_broken"`
	SideRequest          bool      `json:"side_request"`
	UserPrompt           bool      `json:"user_prompt"`
	EstimatedInputTokens int       `json:"estimated_input_tokens"`
	PromptTokens         int       `json:"prompt_tokens"`
	MessageCount         int       `json:"message_count"`
	CacheWriteTTLSeconds int       `json:"cache_write_ttl_seconds"`
	UpgradeConfidence    float64   `json:"upgrade_confidence"`
	UpgradeConfidenceLow bool      `json:"upgrade_confidence_low"`
}

func ParseSwitchShadow(line []byte) (record SwitchShadowRecord, isShadow bool, err error) {
	if !isJSONObject(line) {
		if corruptSwitchShadow(line) {
			return SwitchShadowRecord{}, true, ErrSwitchShadowCorrupt
		}
		return SwitchShadowRecord{}, false, nil
	}
	var export struct {
		Payload json.RawMessage `json:"jsonPayload"`
	}
	if err := json.Unmarshal(line, &export); err != nil {
		return SwitchShadowRecord{}, false, err
	}
	if !isJSONObject(export.Payload) {
		record, isShadow, err = decodeSwitchShadow(line)
	} else if record, isShadow, err = decodeSwitchShadow(export.Payload); isShadow && err == nil && record.Time.IsZero() {
		record.Time, err = exportTimestamp(line)
	}
	if err != nil || !isShadow {
		return SwitchShadowRecord{}, isShadow, err
	}
	return record, true, record.validate()
}

func isJSONObject(line []byte) bool {
	return bytes.HasPrefix(bytes.TrimSpace(line), []byte("{")) && json.Valid(line)
}

func corruptSwitchShadow(line []byte) bool {
	return !json.Valid(line) && bytes.HasPrefix(bytes.TrimSpace(line), []byte("{")) && bytes.Contains(line, []byte(switchShadowMessage))
}

func decodeSwitchShadow(payload []byte) (record SwitchShadowRecord, isShadow bool, err error) {
	var event struct {
		Message any `json:"message"`
		Msg     any `json:"msg"`
	}
	if err := json.Unmarshal(payload, &event); err != nil {
		return SwitchShadowRecord{}, false, err
	}
	if event.Message != switchShadowMessage && event.Msg != switchShadowMessage {
		return SwitchShadowRecord{}, false, nil
	}
	err = json.Unmarshal(payload, &record)
	return record, true, err
}

func exportTimestamp(line []byte) (time.Time, error) {
	var export struct {
		Timestamp time.Time `json:"timestamp"`
	}
	err := json.Unmarshal(line, &export)
	return export.Timestamp, err
}

func (r SwitchShadowRecord) validate() error {
	if r.Time.IsZero() || r.SessionKey == "" || r.FreshModel == "" || r.ServedModel == "" {
		return ErrSwitchShadowIncomplete
	}
	return nil
}

func (r SwitchShadowRecord) Turn() SwitchReplayTurn {
	return SwitchReplayTurn{
		Selected: withoutEffort(r.ServedModel),
		Input: SwitchInput{
			Current:              withoutEffort(r.CurrentModel),
			Fresh:                withoutEffort(r.FreshModel),
			EstimatedInputTokens: r.EstimatedInputTokens,
			PromptTokens:         r.PromptTokens,
			CacheCold:            r.CacheCold,
			PrefixBroken:         r.PrefixBroken,
			SideRequest:          r.SideRequest,
			Now:                  r.Time,
			MessageCount:         r.MessageCount,
			UserPrompt:           r.UserPrompt,
			CacheWriteTTL:        time.Duration(r.CacheWriteTTLSeconds) * time.Second,
			UpgradeConfidence:    r.UpgradeConfidence,
			UpgradeConfidenceLow: r.UpgradeConfidenceLow,
		},
	}
}

func withoutEffort(model string) string {
	_, base := StripEffortSuffix(model)
	return base
}
