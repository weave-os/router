package poolconfig

import "github.com/jackc/pgx/v5/pgxpool"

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
	config.ConnConfig.RuntimeParams["timezone"] = sessionTimeZone
}
