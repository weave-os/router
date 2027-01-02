package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
)

func TranslationCompatibilityMode() (string, error) {
	mode := strings.ToLower(strings.TrimSpace(GetOr("ROUTER_TRANSLATION_COMPATIBILITY_MODE", "shadow")))
	switch mode {
	case "off", "shadow", "enforce":
		return mode, nil
	default:
		return "", fmt.Errorf("invalid ROUTER_TRANSLATION_COMPATIBILITY_MODE %q (expected off, shadow, or enforce)", mode)
	}
}

func MustGet(key string) string {
	v := os.Getenv(key)
	if v == "" {
		panic(fmt.Sprintf("Missing required env var: %s", key))
	}
	return v
}

func GetOr(key, defaultValue string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return defaultValue
}

func ParseModelIDMap(raw string) (map[string]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	out := make(map[string]string)
	for _, pair := range strings.Split(raw, ",") {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			return nil, fmt.Errorf("invalid ROUTER_MODEL_ID_MAP pair %q (expected catalog=upstream)", pair)
		}
		from, to, ok := strings.Cut(pair, "=")
		from = strings.TrimSpace(from)
		to = strings.TrimSpace(to)
		if !ok || from == "" || to == "" {
			return nil, fmt.Errorf("invalid ROUTER_MODEL_ID_MAP pair %q (expected catalog=upstream)", pair)
		}
		if _, dup := out[from]; dup {
			return nil, fmt.Errorf("duplicate ROUTER_MODEL_ID_MAP catalog id %q", from)
		}
		out[from] = to
	}
	return out, nil
}

func PostgresDSN() string {
	if v := os.Getenv("DATABASE_URL"); v != "" {
		return v
	}
	user := MustGet("POSTGRES_USER")
	password := MustGet("POSTGRES_PASSWORD")
	db := MustGet("POSTGRES_DB")
	credentials := url.UserPassword(user, password).String()

	if conn := os.Getenv("POSTGRES_CONNECTION_NAME"); conn != "" {
		return fmt.Sprintf(
			"postgres://%s@/%s?host=/cloudsql/%s",
			credentials,
			url.PathEscape(db),
			conn,
		)
	}

	host := MustGet("POSTGRES_HOST")
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	port := GetOr("POSTGRES_PORT", "5432")
	sslMode := GetOr("POSTGRES_SSLMODE", "require")
	return fmt.Sprintf(
		"postgres://%s@%s/%s?sslmode=%s",
		credentials,
		net.JoinHostPort(host, port),
		url.PathEscape(db),
		sslMode,
	)
}

func CodexExtraCreditsAllowed() (bool, error) {
	raw := strings.TrimSpace(GetOr("ROUTER_CODEX_ALLOW_EXTRA_CREDITS", "false"))
	switch strings.ToLower(raw) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		return false, fmt.Errorf("invalid ROUTER_CODEX_ALLOW_EXTRA_CREDITS %q (expected true or false)", raw)
	}
}
