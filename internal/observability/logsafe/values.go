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

const quotedCredential = `"(?:\\[^\r\n]|[^"\\\r\n])*["\\]?|'(?:\\[^\r\n]|[^'\\\r\n])*['\\]?`

var (
	cookieHeader             = regexp.MustCompile(`(?i)(\b(?:set-)?cookie[ \t]*:[ \t]*)[^\r\n]+`)
	authorizationParams      = regexp.MustCompile(`(?i)(\b(?:proxy[-_])?authorization[ \t]*[:=][ \t]*)[\w.-]+[ \t]+[\w.-]+[ \t]*=[ \t]*[^\s=][^\r\n]*`)
	authorizationBeforeField = regexp.MustCompile(`(?i)(\b(?:proxy[-_])?authorization[ \t]*[:=][ \t]*)\S+([ \t]+(?:` + credentialName + `)[ \t]*[:=])`)
	authorizationToken       = regexp.MustCompile(`(?i)(\b(?:proxy[-_])?authorization[ \t]*[:=][ \t]*)[a-z0-9!#$%&'*+.^_\x60|~-]+[ \t]+(?:` + quotedCredential + `|\S+?([,;]?(?:\s|$)))`)
	escapedAssignment        = regexp.MustCompile(`(?i)\\+"(?:` + credentialName + `)\\+"\s*:\s*(\\+")`)
	sensitiveField           = regexp.MustCompile(`(?i)^(?:` + credentialName + `|key)$`)
	logURL                   = regexp.MustCompile(`(?i)(?:https?://|//|\?)[^\s"'<>]+`)
	credentialAssignment     = regexp.MustCompile(`(?i)(\b(?:` + credentialName + `)\b["']?\s*[:=]\s*)(?:` + quotedCredential + `|(?:(?:bearer|basic)\s+)?[^\s,;&"'}]+)`)
	authScheme               = regexp.MustCompile(`(?i)(\bbearer\s+)[a-z0-9._~+/-]+=*|(\bbasic\s+)[a-z0-9+/]{12,}=*`)
	rawToken                 = regexp.MustCompile(`\b(?:r[kas]_|sk-|AIza|gh[pousr]_|github_pat_|eyJ)[a-zA-Z0-9._~-]{6,}|\b[0-9a-fA-F]{64}\b`)
)

func String[T ~string](value T) T {
	text := string(value)
	if strings.Contains(text, "//") || strings.Contains(text, "?") {
		text = logURL.ReplaceAllStringFunc(text, trafficcapture.RedactURL)
	}
	if strings.ContainsAny(text, ":=") {
		text = cookieHeader.ReplaceAllString(text, "$1"+masked)
		text = authorizationParams.ReplaceAllString(text, "$1"+masked)
		text = authorizationBeforeField.ReplaceAllString(text, "$1"+masked+"$2")
		text = authorizationToken.ReplaceAllString(text, "$1"+masked+"$2")
		if strings.Contains(text, "\\\"") {
			text = redactEscapedAssignments(text)
		}
		text = credentialAssignment.ReplaceAllString(text, "${1}"+masked)
	}
	if strings.ContainsAny(text, " \t\r\n") {
		text = authScheme.ReplaceAllString(text, "${1}${2}"+masked)
	}
	return T(rawToken.ReplaceAllString(text, masked))
}

func redactEscapedAssignments(text string) string {
	var out strings.Builder
	for {
		match := escapedAssignment.FindStringSubmatchIndex(text)
		if match == nil {
			out.WriteString(text)
			return out.String()
		}
		quote := text[match[2]:match[3]]
		out.WriteString(text[:match[1]])
		out.WriteString(masked)
		text = text[match[1]:]
		for {
			before, after, found := strings.Cut(text, quote)
			if !found {
				return out.String()
			}
			text = after
			extraSlashes := len(before) - len(strings.TrimRight(before, "\\"))
			if extraSlashes%(2*len(quote)) == 0 {
				out.WriteString(quote)
				break
			}
		}
	}
}

func Error(err error) slog.Value {
	return safeLogValue(slog.AnyValue(err))
}

func Attr(key string, value any) slog.Attr {
	if sensitiveField.MatchString(key) {
		return slog.String(key, masked)
	}
	return slog.Attr{Key: key, Value: safeLogValue(slog.AnyValue(value))}
}

func safeLogValue(value slog.Value) slog.Value {
	value = value.Resolve()
	switch value.Kind() {
	case slog.KindGroup:
		group := value.Group()
		attrs := make([]slog.Attr, len(group))
		for i, attr := range group {
			attrs[i] = Attr(attr.Key, attr.Value)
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
		clean = append(clean, Attr(key, fields[i+1]))
	}
	return clean
}
