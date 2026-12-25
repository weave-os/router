package otel

import (
	"strings"

	tracev1 "go.opentelemetry.io/proto/otlp/trace/v1"
)

func isManagedIngest(cfg EmitterConfig) bool {
	if cfg.ResourceAttrs["router.deployment_mode"] != "managed" {
		return false
	}
	switch strings.TrimRight(cfg.Endpoint, "/") {
	case "https://app.workweave.ai/api/ingest", "https://staging-01.workweave.ai/api/ingest":
		for name, value := range cfg.Headers {
			if strings.EqualFold(name, "x-router-token") && value != "" {
				return true
			}
		}
	}
	return false
}

func reportingSpans(batch []*tracev1.Span) []*tracev1.Span {
	var spans []*tracev1.Span
	for _, span := range batch {
		switch span.GetName() {
		case "router.decision", "router.upstream", "router.usage_bypass":
			if hasReportingKey(span) {
				spans = append(spans, span)
			}
		}
	}
	return spans
}

func hasReportingKey(span *tracev1.Span) bool {
	var externalID, requestID string
	for _, attr := range span.Attributes {
		switch attr.GetKey() {
		case "external_id":
			externalID = attr.GetValue().GetStringValue()
		case "request_id":
			requestID = attr.GetValue().GetStringValue()
		}
	}
	return externalID != "" && requestID != ""
}
