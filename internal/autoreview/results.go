package autoreview

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
)

type UnavailableReason string

const (
	ReasonTimeout   UnavailableReason = "timeout"
	ReasonError     UnavailableReason = "error"
	ReasonTruncated UnavailableReason = "truncated"
)

type verdictType string

const (
	verdictEvaluated   verdictType = "evaluated"
	verdictUnavailable verdictType = "unavailable"
)

type verdictOutcome string

const (
	outcomeFlagged    verdictOutcome = "flagged"
	outcomeNotFlagged verdictOutcome = "not_flagged"
)

type toolUseVerdict struct {
	Type        verdictType       `json:"type"`
	Outcome     verdictOutcome    `json:"outcome,omitempty"`
	Explanation string            `json:"explanation,omitempty"`
	Reason      UnavailableReason `json:"reason,omitempty"`
}

func unavailable(reason UnavailableReason) toolUseVerdict {
	return toolUseVerdict{Type: verdictUnavailable, Reason: reason}
}

func evaluated(verdict Verdict) toolUseVerdict {
	if !verdict.Flagged {
		return toolUseVerdict{Type: verdictEvaluated, Outcome: outcomeNotFlagged}
	}
	return toolUseVerdict{Type: verdictEvaluated, Outcome: outcomeFlagged, Explanation: verdict.Explanation}
}

func failureReason(err error) UnavailableReason {
	if errors.Is(err, context.DeadlineExceeded) {
		return ReasonTimeout
	}
	return ReasonError
}

type orderedVerdict struct {
	id      string
	verdict toolUseVerdict
}

func renderResults(verdicts []orderedVerdict) []byte {
	var out bytes.Buffer
	out.WriteString(`[{"type":"` + dangerousToolUse + `","status":{"type":"available","tool_uses":{`)
	for index, entry := range verdicts {
		if index > 0 {
			out.WriteByte(',')
		}
		out.WriteString(promptJSON(entry.id))
		out.WriteByte(':')
		encoded, _ := json.Marshal(entry.verdict)
		out.Write(encoded)
	}
	out.WriteString(`}}}]`)
	return out.Bytes()
}

func compactJSON(raw string) string {
	var compact bytes.Buffer
	if json.Compact(&compact, []byte(raw)) != nil {
		return strings.TrimSpace(raw)
	}
	return compact.String()
}
