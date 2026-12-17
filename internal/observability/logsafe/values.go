package logsafe

import (
	"log/slog"
	"reflect"
	"regexp"
	"strings"

	"weave-os/router/internal/trafficcapture"
)

const masked = "[REDACTED]"

const credentialName = `(?:proxy[-_])?authorization|(?:x[-_](?:goog[-_])?)?api[-_]?key|(?:access|refresh|id|auth)[-_]?token|client[-_]?secret|password|credentials?|secret|signature|token|cookie|set-cookie|api[-_]?key[-_]?hash`

var (
	cookieHeader           = regexp.MustCompile(`(?i)(\b(?:set-)?cookie[ \t]*:[ \t]*)[^\r\n]+`)
	multipartAuthorization = regexp.MustCompile(`(?i)(\b(?:proxy[-_])?authorization[ \t]*[:=][ \t]*)[\w.-]+[ \t]+[\w.-]+[ \t]*=[ \t]*[^\s=][^\r\n]*`)
	escapedAssignment      = regexp.MustCompile(`(?i)(\\"(?:` + credentialName + `)\\"\s*:\s*\\")(?:\\\\\\.|[^\\]|\\[^"])*(\\")`)
	sensitiveField         = regexp.MustCompile(`(?i)^(?:` + credentialName + `|key)$`)
	logURL                 = regexp.MustCompile(`(?i)(?:https?://|//|\?)[^\s"'<>]+`)
	credentialAssignment   = regexp.MustCompile(`(?i)(\b(?:` + credentialName + `)\b["']?\s*[:=]\s*)(?:"(?:\\.|[^"\\])*"|'[^']*'|(?:(?:bearer|basic)\s+)?[^\s,;&"'}]+)`)
	authScheme             = regexp.MustCompile(`(?i)(\bbearer\s+)[a-z0-9._~+/-]+=*|(\bbasic\s+)[a-z0-9+/]{12,}=*`)
	rawToken               = regexp.MustCompile(`\b(?:r[kas]_|sk-|AIza|gh[pousr]_|github_pat_|eyJ)[a-zA-Z0-9._~-]{6,}|\b[0-9a-fA-F]{64}\b`)
)

func String[T ~string](value T) T {
	text := string(value)
	if strings.Contains(text, "//") || strings.Contains(text, "?") {
		text = logURL.ReplaceAllStringFunc(text, trafficcapture.RedactURL)
	}
	if strings.ContainsAny(text, ":=") {
		text = cookieHeader.ReplaceAllString(text, "$1"+masked)
		text = multipartAuthorization.ReplaceAllString(text, "$1"+masked)
		text = escapedAssignment.ReplaceAllString(text, "$1"+masked+"$2")
		text = credentialAssignment.ReplaceAllString(text, "${1}"+masked)
	}
	if strings.ContainsAny(text, " \t\r\n") {
		text = authScheme.ReplaceAllString(text, "${1}${2}"+masked)
	}
	return T(rawToken.ReplaceAllString(text, masked))
}

func Error(err error) slog.Value {
	return safeLogValue(slog.AnyValue(err))
}

func safeAttr(attr slog.Attr) slog.Attr {
	if sensitiveField.MatchString(attr.Key) {
		return slog.String(attr.Key, masked)
	}
	return slog.Attr{Key: attr.Key, Value: safeLogValue(attr.Value)}
}

func safeLogValue(value slog.Value) slog.Value {
	value = value.Resolve()
	switch value.Kind() {
	case slog.KindGroup:
		group := value.Group()
		attrs := make([]slog.Attr, len(group))
		for i, attr := range group {
			attrs[i] = safeAttr(attr)
		}
		return slog.GroupValue(attrs...)
	case slog.KindString:
		return slog.StringValue(String(value.String()))
	case slog.KindAny:
		if err, ok := value.Any().(error); ok {
			return slog.StringValue(String(err.Error()))
		}
		if v := reflect.ValueOf(value.Any()); v.Kind() == reflect.String {
			return slog.StringValue(String(v.String()))
		}
		return value
	default:
		return value
	}
}

func Fields(fields []any) []any {
	clean := make([]any, 0, len(fields)/2)
	for i := 0; i+1 < len(fields); i += 2 {
		key, _ := fields[i].(string)
		clean = append(clean, safeAttr(slog.Any(key, fields[i+1])))
	}
	return clean
}
