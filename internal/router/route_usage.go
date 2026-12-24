package router

import "errors"

var ErrRouteUsageTokenInvalid = errors.New("route usage token expired, invalid, or issued to another installation")

var ErrRouteInputInvalid = errors.New("route input is not a valid request for its endpoint")

type RouteResult struct {
	Decision
	UsageToken     string
	DecisionModels []string
}

type RouteUsageReport struct {
	Model                      string
	AppliedEffort              string
	AppliedEffortPresent       bool
	StopReason                 string
	InputTokens                int
	CacheReadInputTokens       int
	CacheCreationInputTokens   int
	CacheCreation1hInputTokens int
	OutputTokens               int
	OutputLimitReached         bool
	InferenceGeo               string
	ServedBy                   string
	InvalidServedBy            bool
	ResponseID                 string
}
