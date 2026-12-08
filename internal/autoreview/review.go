package autoreview

import (
	"context"
	"encoding/json"
	"time"

	"weave-os/router/internal/requestcontext"
)

const (
	ReviewTimeout               = 10 * time.Second
	toolInputCharLimit          = 64_000
	toolInputAggregateCharLimit = 128_000
)

type ToolUse struct {
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

type Lane struct {
	Provider    string
	Credentials *requestcontext.Credentials
}

type Request struct {
	Lane              Lane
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
