package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestBindingNotFoundCooldownFromEnv(t *testing.T) {
	tests := []struct {
		name  string
		raw   string
		unset bool
		want  time.Duration
	}{
		{name: "unset defaults to fifteen minutes", unset: true, want: 900 * time.Second},
		{name: "explicit zero disables the strike", raw: "0", want: 0},
		{name: "positive seconds are taken", raw: "60", want: time.Minute},
		{name: "negative falls back", raw: "-5", want: 900 * time.Second},
		{name: "unparseable falls back", raw: "soon", want: 900 * time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !tt.unset {
				t.Setenv(envBindingNotFoundCooldownSeconds, tt.raw)
			}
			assert.Equal(t, tt.want, bindingNotFoundCooldownFromEnv())
		})
	}
}

func TestBindingHealthFromEnvZeroDisablesStrike(t *testing.T) {
	t.Setenv(envBindingNotFoundCooldownSeconds, "0")
	health := bindingHealthFromEnv()
	health.Strike("synthetic-provider", "synthetic/upstream")
	assert.False(t, health.Struck("synthetic-provider", "synthetic/upstream"))
}
