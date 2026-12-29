package timing

import (
	"context"
	"sync"
	"time"
)

type Stage uint8

const (
	Preparation Stage = iota
	Authentication
	Admission
	Billing
	Selection
	Classification
	ClassifierRPC
	HelperInference
	Credentials
	Translation
	Transport
	UpstreamBody
	AwaitOutput
	Streaming
	RetryWait
	Settlement
	Bookkeeping
	RequestRead
	RequestParsing
	RequestAnalysis
	stageCount
)

var stageNames = [stageCount]string{
	Preparation: "preparation", Authentication: "auth", Admission: "admission", Billing: "billing",
	Selection: "selection", Classification: "classification", ClassifierRPC: "classifier_rpc",
	HelperInference: "helper_inference", Credentials: "credentials", Translation: "translation",
	Transport: "transport", UpstreamBody: "upstream_body", AwaitOutput: "await_output",
	Streaming: "streaming", RetryWait: "retry_wait", Settlement: "settlement",
	Bookkeeping: "bookkeeping", RequestRead: "request_read", RequestParsing: "request_parsing",
	RequestAnalysis: "request_analysis",
}

func (s Stage) String() string { return stageNames[s] }

const maxIntervals = 128

type interval struct {
	start, end time.Duration
	stage      Stage
}

type CriticalPath struct {
	entry time.Time
	now   func() time.Time

	mu            sync.Mutex
	preparedFrom  time.Duration
	firstDispatch time.Duration
	firstOutput   time.Duration
	preparing     bool
	dispatched    bool
	hasOutput     bool
	intervals     [maxIntervals]interval
	recorded      int
	dropped       int
}

type criticalPathKey struct{}

func WithCriticalPath(ctx context.Context, now func() time.Time) (context.Context, *CriticalPath) {
	p := &CriticalPath{entry: now(), now: now}
	return context.WithValue(ctx, criticalPathKey{}, p), p
}

func WithoutCriticalPath(ctx context.Context) context.Context {
	if PathFrom(ctx) == nil {
		return ctx
	}
	return context.WithValue(ctx, criticalPathKey{}, (*CriticalPath)(nil))
}

func PathFrom(ctx context.Context) *CriticalPath {
	p, _ := ctx.Value(criticalPathKey{}).(*CriticalPath)
	return p
}

type StageTimer struct {
	path  *CriticalPath
	start time.Time
	stage Stage
}

func (p *CriticalPath) Start(stage Stage) StageTimer {
	if p == nil {
		return StageTimer{}
	}
	return StageTimer{path: p, start: p.now(), stage: stage}
}

func (t *StageTimer) End() {
	if t.path == nil {
		return
	}
	t.path.record(t.stage, t.start, t.path.now())
	t.path = nil
}

func Measure[T any](ctx context.Context, stage Stage, work func() T) T {
	timer := PathFrom(ctx).Start(stage)
	defer timer.End()
	return work()
}

func (p *CriticalPath) PrepareUntilDispatch() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.preparing || p.dispatched {
		return
	}
	p.preparedFrom, p.preparing = p.now().Sub(p.entry), true
}

func (p *CriticalPath) record(stage Stage, start, end time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.recordLocked(interval{start.Sub(p.entry), end.Sub(p.entry), stage})
}

func (p *CriticalPath) recordLocked(measured interval) {
	if p.recorded == len(p.intervals) {
		p.dropped++
		return
	}
	p.intervals[p.recorded] = measured
	p.recorded++
}

func (p *CriticalPath) dispatch(at time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.dispatched {
		return
	}
	p.firstDispatch, p.dispatched = at.Sub(p.entry), true
	p.finishPreparationLocked(p.firstDispatch)
}

func (p *CriticalPath) finishPreparationLocked(at time.Duration) {
	if p.preparing {
		p.recordLocked(interval{p.preparedFrom, at, Preparation})
		p.preparing = false
	}
}

func (p *CriticalPath) output(at time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.hasOutput {
		p.firstOutput, p.hasOutput = at.Sub(p.entry), true
	}
}
