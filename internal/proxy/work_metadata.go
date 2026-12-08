package proxy

import (
	"context"
	"net/http"
	"strings"

	"weave-os/router/internal/auth"
	"weave-os/router/internal/telemetry"
)

const (
	workItemIDHeader        = "X-Weave-Work-Item-Id"
	agentNameHeader         = "X-Weave-Agent-Name"
	agentIDHeader           = "X-Weave-Agent-Id"
	parentAgentIDHeader     = "X-Weave-Parent-Agent-Id"
	maxWorkMetadataValueLen = 128
	workMetadataPunctuation = "-_.:/@"
)

func validWorkMetadataValue(raw string) string {
	value := strings.TrimSpace(raw)
	if value == "" || len(value) > maxWorkMetadataValueLen {
		return ""
	}
	for _, char := range value {
		allowed := (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') || (char >= '0' && char <= '9') || strings.ContainsRune(workMetadataPunctuation, char)
		if !allowed {
			return ""
		}
	}
	return value
}

func workMetadataAttrs(ctx context.Context, headers http.Header) []telemetry.Attr {
	workItemID := validWorkMetadataValue(headers.Get(workItemIDHeader))
	if session := auth.DelegatedSessionFrom(ctx); session != nil && session.TaskID != "" {
		workItemID = validWorkMetadataValue(session.TaskID)
	}
	attrs := telemetry.NewAttrBuilder(4)
	for _, field := range []struct{ key, value string }{
		{"work.item.id", workItemID},
		{"gen_ai.agent.name", validWorkMetadataValue(headers.Get(agentNameHeader))},
		{"gen_ai.agent.id", validWorkMetadataValue(headers.Get(agentIDHeader))},
		{"work.agent.parent.id", validWorkMetadataValue(headers.Get(parentAgentIDHeader))},
	} {
		if field.value != "" {
			attrs.String(field.key, field.value)
		}
	}
	return attrs.Build()
}
