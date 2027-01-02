package poolconfig

import (
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	lockTimeout      = "1s"
	statementTimeout = "10s"
	sessionTimeZone  = "UTC"
)

func ConfigureTimeouts(config *pgxpool.Config) {
	if config.ConnConfig.RuntimeParams == nil {
		config.ConnConfig.RuntimeParams = make(map[string]string)
	}
	config.ConnConfig.RuntimeParams["lock_timeout"] = lockTimeout
	config.ConnConfig.RuntimeParams["statement_timeout"] = statementTimeout
	for key := range config.ConnConfig.RuntimeParams {
		if strings.EqualFold(key, "timezone") {
			delete(config.ConnConfig.RuntimeParams, key)
		}
	}
	config.ConnConfig.RuntimeParams["timezone"] = sessionTimeZone
}
