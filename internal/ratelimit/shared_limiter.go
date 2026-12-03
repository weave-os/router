package ratelimit

import (
	"context"
	"errors"
	"math"
	"sync"
	"time"
)

type Surface string

const SurfaceRoute Surface = "route"

const (
	Window              = time.Minute
	DefaultSyncInterval = time.Second
	windowRetention     = 3 * Window
	idleEviction        = 2 * Window
)

type WindowKey struct {
	InstallationID string
	Surface        Surface
}

type WindowTotals struct {
	Current  int64
	Previous int64
}

type WindowStore interface {
	AddRequests(ctx context.Context, key WindowKey, windowStart, previousWindowStart time.Time, count int64) (WindowTotals, error)
	DeleteWindowsBefore(ctx context.Context, cutoff time.Time) error
}

type Decision struct {
	Allowed    bool
	Limit      int
	Remaining  int
	RetryAfter time.Duration
	Reset      time.Time
}

type pendingCount struct {
	windowStart time.Time
	count       int64
}

type keyState struct {
	windowStart time.Time
	shared      WindowTotals
	pending     []pendingCount
	lastSeen    time.Time
}

type SharedLimiter struct {
	store       WindowStore
	now         func() time.Time
	onSyncError func(error)

	mu         sync.Mutex
	keys       map[WindowKey]*keyState
	lastPruned time.Time
}

func NewSharedLimiter(store WindowStore, now func() time.Time, onSyncError func(error)) *SharedLimiter {
	if now == nil {
		now = time.Now
	}
	if onSyncError == nil {
		onSyncError = func(error) {}
	}
	return &SharedLimiter{store: store, now: now, onSyncError: onSyncError, keys: make(map[WindowKey]*keyState)}
}

func (l *SharedLimiter) Admit(key WindowKey, perMinute int) Decision {
	at := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	state := l.stateAt(key, at)
	state.lastSeen = at
	current := state.shared.Current + state.pendingIn(state.windowStart)
	weightedPrevious := float64(state.shared.Previous) * (1 - windowElapsed(state.windowStart, at))
	estimate := weightedPrevious + float64(current)
	reset := state.windowStart.Add(Window)
	if estimate+1 <= float64(perMinute) {
		state.addPending(state.windowStart, 1)
		return Decision{Allowed: true, Limit: perMinute, Remaining: max(int(float64(perMinute)-estimate-1), 0), Reset: reset}
	}
	return Decision{Limit: perMinute, RetryAfter: retryAfter(state.windowStart, at, state.shared.Previous, current, perMinute), Reset: reset}
}

func (l *SharedLimiter) stateAt(key WindowKey, at time.Time) *keyState {
	windowStart := at.Truncate(Window)
	state, ok := l.keys[key]
	if !ok {
		state = &keyState{windowStart: windowStart}
		l.keys[key] = state
		return state
	}
	if state.windowStart.Equal(windowStart) {
		return state
	}
	previous := int64(0)
	if state.windowStart.Equal(windowStart.Add(-Window)) {
		previous = state.shared.Current + state.pendingIn(state.windowStart)
	}
	state.windowStart = windowStart
	state.shared = WindowTotals{Previous: previous}
	return state
}

func (s *keyState) pendingIn(windowStart time.Time) int64 {
	var total int64
	for _, entry := range s.pending {
		if entry.windowStart.Equal(windowStart) {
			total += entry.count
		}
	}
	return total
}

func (s *keyState) addPending(windowStart time.Time, count int64) {
	for i := range s.pending {
		if s.pending[i].windowStart.Equal(windowStart) {
			s.pending[i].count += count
			return
		}
	}
	s.pending = append(s.pending, pendingCount{windowStart: windowStart, count: count})
}

func windowElapsed(windowStart, at time.Time) float64 {
	return min(max(float64(at.Sub(windowStart))/float64(Window), 0), 1)
}

func retryAfter(windowStart, at time.Time, previous, current int64, perMinute int) time.Duration {
	limit := float64(perMinute)
	if float64(current)+1 <= limit && previous > 0 {
		admitsAt := 1 - (limit-float64(current)-1)/float64(previous)
		return atLeastOneSecond(windowStart.Add(time.Duration(admitsAt * float64(Window))).Sub(at))
	}
	nextWindow := windowStart.Add(Window)
	admitsAt := 0.0
	if current > 0 {
		admitsAt = max(1-(limit-1)/float64(current), 0)
	}
	return atLeastOneSecond(nextWindow.Add(time.Duration(admitsAt * float64(Window))).Sub(at))
}

func atLeastOneSecond(wait time.Duration) time.Duration {
	return max(time.Duration(math.Ceil(wait.Seconds()))*time.Second, time.Second)
}

type syncItem struct {
	key         WindowKey
	windowStart time.Time
	count       int64
}

func (l *SharedLimiter) Sync(ctx context.Context) {
	at := l.now()
	var syncErr error
	for _, item := range l.takePending(at) {
		totals, err := l.store.AddRequests(ctx, item.key, item.windowStart, item.windowStart.Add(-Window), item.count)
		l.applySync(item, totals, err)
		syncErr = errors.Join(syncErr, err)
	}
	syncErr = errors.Join(syncErr, l.prune(ctx, at))
	if syncErr != nil {
		l.onSyncError(syncErr)
	}
}

func (l *SharedLimiter) takePending(at time.Time) []syncItem {
	l.mu.Lock()
	defer l.mu.Unlock()
	var items []syncItem
	for key, state := range l.keys {
		l.stateAt(key, at)
		if len(state.pending) == 0 && at.Sub(state.lastSeen) > idleEviction {
			delete(l.keys, key)
			continue
		}
		hasCurrent := false
		for _, entry := range state.pending {
			if entry.windowStart.Before(at.Add(-windowRetention)) {
				continue
			}
			items = append(items, syncItem{key: key, windowStart: entry.windowStart, count: entry.count})
			hasCurrent = hasCurrent || entry.windowStart.Equal(state.windowStart)
		}
		state.pending = nil
		if !hasCurrent {
			items = append(items, syncItem{key: key, windowStart: state.windowStart})
		}
	}
	return items
}

func (l *SharedLimiter) applySync(item syncItem, totals WindowTotals, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	state, ok := l.keys[item.key]
	if !ok {
		return
	}
	if err != nil {
		if item.count > 0 {
			state.addPending(item.windowStart, item.count)
		}
		return
	}
	if state.windowStart.Equal(item.windowStart) {
		state.shared = totals
	}
}

func (l *SharedLimiter) prune(ctx context.Context, at time.Time) error {
	l.mu.Lock()
	due := at.Sub(l.lastPruned) >= Window
	if due {
		l.lastPruned = at
	}
	l.mu.Unlock()
	if !due {
		return nil
	}
	return l.store.DeleteWindowsBefore(ctx, at.Truncate(Window).Add(-windowRetention))
}

func (l *SharedLimiter) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = DefaultSyncInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			l.Sync(ctx)
		}
	}
}
