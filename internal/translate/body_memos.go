package translate

import "sync/atomic"

type bodyMemos struct {
	stats atomic.Pointer[envelopeBodyStats]
	tools atomic.Pointer[toolHistory]
}

func (m *bodyMemos) forget() {
	m.stats.Store(nil)
	m.tools.Store(nil)
}
