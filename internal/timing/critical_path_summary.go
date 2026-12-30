package timing

import (
	"cmp"
	"slices"
	"time"
)

type Window struct {
	Total        time.Duration
	Unattributed time.Duration
	Coarse       time.Duration
	Stages       [stageCount]time.Duration
}

type CriticalPathSummary struct {
	Request          Window
	PreDispatch      Window
	Dispatched       bool
	HasOutput        bool
	FirstOutput      time.Duration
	DroppedIntervals int
	observed         stageSet
}

type stageSet uint32

func (s stageSet) has(stage Stage) bool { return s&(1<<stage) != 0 }

func (s CriticalPathSummary) Observed(stage Stage) bool { return s.observed.has(stage) }

type boundary struct {
	at    time.Duration
	stage Stage
	delta int8
}

func (p *CriticalPath) Summary() CriticalPathSummary {
	p.mu.Lock()
	defer p.mu.Unlock()
	elapsed := p.now().Sub(p.entry)
	p.finishPreparationLocked(elapsed)
	summary := CriticalPathSummary{
		Request: Window{Total: elapsed}, PreDispatch: Window{Total: elapsed},
		Dispatched: p.dispatched, HasOutput: p.hasOutput, FirstOutput: p.firstOutput, DroppedIntervals: p.dropped,
	}
	if p.dispatched {
		summary.PreDispatch.Total = p.firstDispatch
	}
	var storage [2 * maxIntervals]boundary
	summary.attribute(p.boundariesLocked(storage[:0], elapsed, &summary.observed))
	return summary
}

func (p *CriticalPath) boundariesLocked(boundaries []boundary, elapsed time.Duration, observed *stageSet) []boundary {
	for _, measured := range p.intervals[:p.recorded] {
		*observed |= 1 << measured.stage
		if end := min(measured.end, elapsed); measured.start < end {
			boundaries = append(boundaries, boundary{measured.start, measured.stage, 1}, boundary{end, measured.stage, -1})
		}
	}
	slices.SortFunc(boundaries, func(a, b boundary) int { return cmp.Compare(a.at, b.at) })
	return boundaries
}

func (s *CriticalPathSummary) attribute(boundaries []boundary) {
	var open [stageCount]int8
	var active stageSet
	var reached time.Duration
	for _, edge := range boundaries {
		s.addSegment(reached, edge.at, active)
		reached = edge.at
		open[edge.stage] += edge.delta
		if open[edge.stage] == 0 {
			active &^= 1 << edge.stage
		} else {
			active |= 1 << edge.stage
		}
	}
	s.addSegment(reached, s.Request.Total, active)
}

func (s *CriticalPathSummary) addSegment(from, to time.Duration, active stageSet) {
	s.Request.add(to-from, active)
	dispatch := s.PreDispatch.Total
	s.PreDispatch.add(min(to, dispatch)-min(from, dispatch), active)
}

func (w *Window) add(elapsed time.Duration, active stageSet) {
	switch active {
	case 0:
		w.Unattributed += elapsed
	case 1 << Preparation:
		w.Coarse += elapsed
	}
	for stage := range stageCount {
		if active.has(stage) {
			w.Stages[stage] += elapsed
		}
	}
}
