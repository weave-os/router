package logsafe

import (
	"log/slog"
	"regexp"
	"slices"
	"strings"

	"weave-os/router/internal/trafficcapture"
)

const masked = "[REDACTED]"

const credentialName = `(?:proxy[-_])?authorization|(?:x[-_](?:goog[-_])?)?api[-_]?key|(?:access|refresh|id|auth)[-_]?token|client[-_]?secret|password|credentials?|secret|signature|token|api[-_]?key[-_]?hash`

var (
	sensitiveField       = regexp.MustCompile(`(?i)^(?:` + credentialName + `|key|cookie|set-cookie)$`)
	logURL               = regexp.MustCompile(`(?i)https?://[^\s"'<>]+`)
	credentialAssignment = regexp.MustCompile(`(?i)(\b(?:` + credentialName + `)\b["']?\s*[:=]\s*)(?:"(?:\\.|[^"\\])*"|'[^']*'|(?:(?:bearer|basic)\s+)?[^\s,;&"'}]+)`)
	authScheme           = regexp.MustCompile(`(?i)(\bbearer\s+)[a-z0-9._~+/-]+=*|(\bbasic\s+)[a-z0-9+/]{12,}=*`)
	rawToken             = regexp.MustCompile(`\b(?:r[kas]_|sk-|AIza|gh[pousr]_|github_pat_|eyJ)[a-zA-Z0-9._~-]{6,}|\b[0-9a-fA-F]{64}\b`)
)

func String[T ~string](value T) T {
	text := string(value)
	if strings.Contains(text, "://") {
		text = logURL.ReplaceAllStringFunc(text, trafficcapture.RedactURL)
	}
	if strings.ContainsAny(text, ":=") {
		text = credentialAssignment.ReplaceAllString(text, "${1}"+masked)
	}
	if strings.ContainsAny(text, " \t\r\n") {
		text = authScheme.ReplaceAllString(text, "${1}${2}"+masked)
	}
	if rawToken.MatchString(text) {
		text = rawToken.ReplaceAllString(text, masked)
	}
	return T(text)
}

type logErrorValue struct{ err error }

func Error(err error) slog.LogValuer {
	return logErrorValue{err: err}
}

func (v logErrorValue) LogValue() slog.Value {
	return safeLogValue(slog.AnyValue(v.err))
}

func safeLogValue(value slog.Value) slog.Value {
	value = value.Resolve()
	switch value.Kind() {
	case slog.KindGroup:
		attrs := slices.Clone(value.Group())
		for i, attr := range attrs {
			if sensitiveField.MatchString(attr.Key) {
				attrs[i].Value = slog.StringValue(masked)
			} else {
				attrs[i].Value = safeLogValue(attr.Value)
			}
		}
		return slog.GroupValue(attrs...)
	case slog.KindString:
		return slog.StringValue(String(value.String()))
	case slog.KindAny:
		if err, ok := value.Any().(error); ok {
			return slog.StringValue(String(err.Error()))
		}
		return value
	default:
		return value
	}
}

func Fields(fields []any) []any {
	clean := slices.Clone(fields)
	for i := 1; i < len(clean); i += 2 {
		key, _ := clean[i-1].(string)
		if sensitiveField.MatchString(key) {
			clean[i] = masked
			continue
		}
		switch value := clean[i].(type) {
		case string:
			clean[i] = String(value)
		case error:
			clean[i] = Error(value)
		}
	}
	return clean
}
