package profiling

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func validIdentity() Identity {
	return Identity{Environment: "production", Service: "router", Revision: "router-00123-abc", Commit: "738f3a976593", Instance: "4f2c9a1b"}
}

func validConfig() Config {
	return Config{Identity: validIdentity(), Interval: 10 * time.Minute, CPUDuration: 10 * time.Second}
}

func TestObjectKeyLayout(t *testing.T) {
	start := time.Date(2026, 12, 28, 21, 5, 12, 123_000_000, time.UTC)
	assert.Equal(t,
		"v1/production/router/cpu/2026/12/28/21/20261228T210512.123Z_10000_router-00123-abc_738f3a976593_4f2c9a1b.pb.gz",
		validIdentity().objectKey(TypeCPU, start, 10*time.Second))
}

func TestObjectKeyPartitionsByUTCStart(t *testing.T) {
	zone := time.FixedZone("UTC+2", 2*60*60)
	start := time.Date(2026, 12, 28, 23, 5, 12, 0, zone)
	key := validIdentity().objectKey(TypeAllocSpace, start, time.Minute)
	require.True(t, strings.HasPrefix(key, "v1/production/router/alloc_space/2026/12/28/21/20261228T210512.000Z_60000_"), key)
}

func TestIdentityRejectsUnsafeSegments(t *testing.T) {
	for _, value := range []string{"", "Prod", "a_b", "a/b", "-a", "a b", strings.Repeat("a", 64)} {
		identity := validIdentity()
		identity.Environment = value
		require.Error(t, identity.validate(), value)
	}
	identity := validIdentity()
	identity.Service = strings.Repeat("a", 63)
	assert.NoError(t, identity.validate())
}

func TestConfigValidateBounds(t *testing.T) {
	valid := validConfig()
	require.NoError(t, valid.Validate())
	withoutCPU := valid
	withoutCPU.CPUDuration = 0
	require.NoError(t, withoutCPU.Validate())
	for name, mutate := range map[string]func(*Config){
		"interval too short": func(c *Config) { c.Interval = 30 * time.Second },
		"interval too long":  func(c *Config) { c.Interval = 2 * time.Hour },
		"cpu too short":      func(c *Config) { c.CPUDuration = time.Millisecond },
		"cpu too long":       func(c *Config) { c.CPUDuration = 31 * time.Second },
		"cpu above a tenth":  func(c *Config) { c.Interval = time.Minute; c.CPUDuration = 10 * time.Second },
		"bad identity":       func(c *Config) { c.Identity.Revision = "" },
	} {
		config := valid
		mutate(&config)
		assert.Error(t, config.Validate(), name)
	}
}

func TestDailyBudgetResetsEachUTCDay(t *testing.T) {
	budget := dailyBudget{limit: 100}
	day := time.Date(2026, 12, 28, 1, 0, 0, 0, time.UTC)
	assert.True(t, budget.spend(day, 60))
	assert.False(t, budget.spend(day.Add(time.Hour), 60))
	assert.True(t, budget.spend(day.Add(24*time.Hour), 60))
	assert.False(t, budget.spend(day, 60), "a clock that steps back must not refill the budget")
}

func TestIsObjectKeyMatchesOnlyTheLayout(t *testing.T) {
	start := time.Date(2026, 12, 28, 21, 5, 12, 0, time.UTC)
	for _, profileType := range []Type{TypeCPU, TypeAllocSpace, TypeInuseSpace} {
		assert.True(t, IsObjectKey(validIdentity().objectKey(profileType, start, time.Minute)))
	}
	key := validIdentity().objectKey(TypeCPU, start, time.Minute)
	for _, name := range []string{"", "v1/backup.pb.gz", "v1/production/router/cpu/notes.pb.gz", "v2" + key[2:], key + ".partial", "x/" + key, strings.Replace(key, "/cpu/", "/heap/", 1)} {
		assert.False(t, IsObjectKey(name), name)
	}
}
