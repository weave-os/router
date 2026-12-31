package policyregistry

import (
	"context"
	"slices"
)

type RequestRelease struct {
	cache             *ServingRuntimeCache
	ctxErr            func() error
	key               servingSnapshotKey
	snapshot          *Snapshot
	selectionSetsRead map[ObjectRef]SelectionSetView
}

func (c *ServingRuntimeCache) ForRequest(ctx context.Context) *RequestRelease {
	return &RequestRelease{cache: c, ctxErr: ctx.Err}
}

func (r *RequestRelease) Prepared(admission SessionReleaseBinding) bool {
	if r == nil || r.cache == nil || r.ctxErr() != nil {
		return false
	}
	key := servingSnapshotKeyOf(admission)
	if r.snapshot != nil && r.key == key {
		return true
	}
	snapshot, exists := r.cache.loaded.Get(key)
	if exists {
		r.key, r.snapshot = key, snapshot
		r.cache.selectionSets.Get(key.Binding)
	}
	return exists
}

func (r *RequestRelease) Snapshot(ctx context.Context, admission SessionReleaseBinding) (*Snapshot, error) {
	if r.snapshot != nil && r.key == servingSnapshotKeyOf(admission) {
		return r.snapshot, nil
	}
	snapshot, err := r.cache.Snapshot(ctx, admission)
	if err != nil {
		return nil, err
	}
	if set, wasRead := r.selectionSetsRead[admission.Selection.Binding]; wasRead {
		r.cache.selectionSets.Add(admission.Selection.Binding, set)
	}
	return snapshot, nil
}

func (r *RequestRelease) heldSelectionSet(ref ObjectRef) (SelectionSetView, bool) {
	if r == nil || r.cache == nil {
		return SelectionSetView{}, false
	}
	return r.cache.selectionSets.Get(ref)
}

func (r *RequestRelease) holdSelectionSet(ref ObjectRef, set SelectionSetView) {
	if r == nil || r.cache == nil {
		return
	}
	if slices.ContainsFunc(r.cache.loaded.Keys(), func(key servingSnapshotKey) bool { return key.Binding == ref }) {
		r.cache.selectionSets.Add(ref, set)
		return
	}
	if r.selectionSetsRead == nil {
		r.selectionSetsRead = make(map[ObjectRef]SelectionSetView, 1)
	}
	r.selectionSetsRead[ref] = set
}
