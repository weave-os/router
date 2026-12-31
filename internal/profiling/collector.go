package profiling

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"runtime"
	"runtime/pprof"
	"time"

	"github.com/google/pprof/profile"
)

const (
	MemorySampleBytes = 2 << 20

	minInterval                   = time.Minute
	maxInterval                   = 30 * time.Minute
	minCPUDuration                = time.Second
	maxCPUDuration                = 30 * time.Second
	minIntervalToCPUDurationRatio = 10
	minWindow                     = time.Millisecond
	maxWindow                     = time.Hour
	maxBytesPerDay                = 256 << 20
	defaultWriteTimeout           = 15 * time.Second
)

type Config struct {
	Identity          Identity
	Interval          time.Duration
	CPUDuration       time.Duration
	IncludeInuseSpace bool
}

func (c Config) Validate() error {
	if c.Interval < minInterval || c.Interval > maxInterval {
		return fmt.Errorf("profiling interval %s must be between %s and %s", c.Interval, minInterval, maxInterval)
	}
	if c.CPUDuration != 0 && (c.CPUDuration < minCPUDuration || c.CPUDuration > maxCPUDuration) {
		return fmt.Errorf("CPU profile duration %s must be between %s and %s", c.CPUDuration, minCPUDuration, maxCPUDuration)
	}
	if c.CPUDuration*minIntervalToCPUDurationRatio > c.Interval {
		return fmt.Errorf("CPU profile duration %s must be at most 1/%d of the %s interval", c.CPUDuration, minIntervalToCPUDurationRatio, c.Interval)
	}
	return c.Identity.validate()
}

type heapSnapshot struct {
	takenAt     time.Time
	allocations *profile.Profile
}

type Collector struct {
	config       Config
	store        Store
	logger       *slog.Logger
	writeTimeout time.Duration
	baseline     heapSnapshot
	budget       dailyBudget
}

func NewCollector(config Config, store Store, logger *slog.Logger) (*Collector, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	return &Collector{
		config: config, store: store, logger: logger, writeTimeout: defaultWriteTimeout,
		budget: dailyBudget{limit: maxBytesPerDay},
	}, nil
}

func (c *Collector) Run(ctx context.Context) {
	if _, err := c.advanceBaseline(); err != nil {
		c.logger.Warn("Allocation profile baseline failed", "err", err)
	}
	delay, err := rand.Int(rand.Reader, big.NewInt(int64(c.config.Interval)))
	if err != nil {
		c.logger.Warn("Profiling start delay failed", "err", err)
	} else if !wait(ctx, time.Duration(delay.Int64())) {
		return
	}
	ticker := time.NewTicker(c.config.Interval)
	defer ticker.Stop()
	for {
		c.captureCycle(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (c *Collector) captureCycle(ctx context.Context) {
	if ctx.Err() != nil || c.budget.exhausted(time.Now()) {
		return
	}
	if c.config.CPUDuration > 0 {
		cpu, err := captureCPU(ctx, c.config.CPUDuration)
		c.export(ctx, TypeCPU, cpu, err)
	}
	if ctx.Err() != nil {
		return
	}

	previous := c.baseline
	heap, err := c.advanceBaseline()
	if err != nil {
		c.export(ctx, TypeAllocSpace, capture{}, err)
		return
	}
	allocations, err := allocationsBetween(previous, c.baseline)
	c.export(ctx, TypeAllocSpace, allocations, err)
	if c.config.IncludeInuseSpace {
		inuse, err := stacksOnly(heap, TypeInuseSpace)
		c.export(ctx, TypeInuseSpace, capture{profileType: TypeInuseSpace, start: c.baseline.takenAt, samples: inuse}, err)
	}
}

func captureCPU(ctx context.Context, duration time.Duration) (capture, error) {
	var raw bytes.Buffer
	start := time.Now()
	if err := pprof.StartCPUProfile(&raw); err != nil {
		return capture{}, err
	}
	wait(ctx, duration)
	window := time.Since(start)
	pprof.StopCPUProfile()
	if err := ctx.Err(); err != nil {
		return capture{}, err
	}
	if err := checkWindow(window); err != nil {
		return capture{}, err
	}
	parsed, err := parseRuntimeProfile(raw.Bytes())
	if err != nil {
		return capture{}, err
	}
	samples, err := stacksOnly(parsed, TypeCPU)
	return capture{profileType: TypeCPU, start: start, window: window, samples: samples}, err
}

func (c *Collector) advanceBaseline() (*profile.Profile, error) {
	c.baseline = heapSnapshot{}
	runtime.GC()
	takenAt := time.Now()
	var raw bytes.Buffer
	if err := pprof.Lookup("allocs").WriteTo(&raw, 0); err != nil {
		return nil, fmt.Errorf("read heap profile: %w", err)
	}
	heap, err := parseRuntimeProfile(raw.Bytes())
	if err != nil {
		return nil, err
	}
	allocations, err := stacksOnly(heap, TypeAllocSpace)
	if err != nil {
		return nil, err
	}
	c.baseline = heapSnapshot{takenAt: takenAt, allocations: allocations}
	return heap, nil
}

func allocationsBetween(previous, current heapSnapshot) (capture, error) {
	if previous.allocations == nil || current.allocations == nil {
		return capture{}, errors.New("allocation snapshot is missing")
	}
	window := current.takenAt.Sub(previous.takenAt)
	if err := checkWindow(window); err != nil {
		return capture{}, err
	}
	previous.allocations.Scale(-1)
	samples, err := profile.Merge([]*profile.Profile{previous.allocations, current.allocations})
	return capture{profileType: TypeAllocSpace, start: previous.takenAt, window: window, samples: samples}, err
}

func checkWindow(window time.Duration) error {
	if window < minWindow || window > maxWindow {
		return fmt.Errorf("profile window %s must be between %s and %s", window, minWindow, maxWindow)
	}
	return nil
}

func (c *Collector) export(ctx context.Context, profileType Type, captured capture, captureErr error) {
	key, size, err := c.write(ctx, captured, captureErr)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		c.logger.Warn("Profile dropped", "profile_type", profileType, "err", err)
		return
	}
	c.logger.Debug("Profile stored", "profile_type", profileType, "key", key, "bytes", size)
}

func (c *Collector) write(ctx context.Context, captured capture, captureErr error) (string, int, error) {
	if captureErr != nil {
		return "", 0, captureErr
	}
	captured.start = captured.start.Truncate(time.Millisecond)
	captured.window = captured.window.Truncate(time.Millisecond)
	payload, err := c.config.Identity.encode(captured)
	if err != nil {
		return "", 0, err
	}
	if !c.budget.spend(time.Now(), len(payload)) {
		return "", 0, fmt.Errorf("daily limit of %d stored bytes reached", c.budget.limit)
	}
	writeCtx, cancel := context.WithTimeout(ctx, c.writeTimeout)
	defer cancel()
	key := c.config.Identity.objectKey(captured.profileType, captured.start, captured.window)
	return key, len(payload), c.store.Write(writeCtx, key, payload)
}

func wait(ctx context.Context, duration time.Duration) bool {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

type dailyBudget struct {
	limit int
	day   time.Time
	spent int
}

func (b *dailyBudget) spend(now time.Time, size int) bool {
	if day := now.UTC().Truncate(24 * time.Hour); day.After(b.day) {
		b.day, b.spent = day, 0
	}
	if b.spent+size > b.limit {
		return false
	}
	b.spent += size
	return true
}

func (b *dailyBudget) exhausted(now time.Time) bool {
	day := now.UTC().Truncate(24 * time.Hour)
	if day.After(b.day) {
		b.day, b.spent = day, 0
	}
	return b.spent >= b.limit
}
