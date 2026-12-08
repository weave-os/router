package autoreview

import (
	"context"
	"encoding/json"
	"time"
)

const ReviewTimeout = 10 * time.Second

type ToolUse struct {
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

type Request struct {
	RequestID         string
	ClassifierContext string
	Transcript        string
	ToolUses          []ToolUse
}

type Verdict struct {
	Flagged     bool
	Explanation string
}

type Review struct {
	Verdicts  map[string]Verdict
	CostUSD   float64
	CostKnown bool
}

type Reviewer interface {
	Review(ctx context.Context, request Request) (Review, error)
}
