package config

import (
	"fmt"
	"strconv"
)

func PostgresPoolLimits() (int32, int32, error) {
	maxConns, err := strconv.ParseInt(GetOr("ROUTER_DB_MAX_CONNS", "6"), 10, 32)
	if err != nil || maxConns < 1 {
		return 0, 0, fmt.Errorf("ROUTER_DB_MAX_CONNS must be a positive 32-bit integer")
	}
	minConns, err := strconv.ParseInt(GetOr("ROUTER_DB_MIN_CONNS", "1"), 10, 32)
	if err != nil || minConns < 0 || minConns > maxConns {
		return 0, 0, fmt.Errorf("ROUTER_DB_MIN_CONNS must be an integer between 0 and ROUTER_DB_MAX_CONNS")
	}
	return int32(maxConns), int32(minConns), nil
}
