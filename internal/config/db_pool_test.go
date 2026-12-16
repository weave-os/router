package config

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestPostgresPoolLimits(t *testing.T) {
	for _, tc := range []struct {
		max, min         string
		wantMax, wantMin int32
		bad              bool
	}{{"", "", 6, 1, false}, {"12", "0", 12, 0, false}, {"2", "2", 2, 2, false}, {"0", "0", 0, 0, true}, {"2", "3", 0, 0, true}, {"2", "-1", 0, 0, true}, {"1.1", "0", 0, 0, true}, {"2147483648", "0", 0, 0, true}} {
		t.Run(tc.max+"_"+tc.min, func(t *testing.T) {
			t.Setenv("ROUTER_DB_MAX_CONNS", tc.max)
			t.Setenv("ROUTER_DB_MIN_CONNS", tc.min)
			max, min, err := PostgresPoolLimits()
			if tc.bad {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.wantMax, max)
			require.Equal(t, tc.wantMin, min)
		})
	}
}
