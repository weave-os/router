package hmm

import "weave-os/router/internal/router/continuity"

type Config = continuity.AuthoritativeConfig

func DefaultConfig() Config { return continuity.DefaultAuthoritativeConfig() }
