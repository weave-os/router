package router

import "errors"

var ErrRouteUsageTokenInvalid = errors.New("route usage token expired, invalid, or issued to another installation")

type RouteResult struct {
	Decision
	UsageToken string
}

type RouteUsageReport struct {
	Model                    string
	StopReason               string
	InputTokens              int
	CacheReadInputTokens     int
	CacheCreationInputTokens int
	OutputTokens             int
}

const StopReasonMaxTokens = "max_tokens"

func (r RouteUsageReport) OutputLimitReached() bool { return r.StopReason == StopReasonMaxTokens }
