// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package domain

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/invariants"
	"github.com/synnaxlabs/x/telem"
)

type index struct {
	indexPersist    *indexPersist
	onHistoryChange func(context.Context, telem.TimeRange)
	alamos.Instrumentation
	mu struct {
		pointers []pointer
		// staged holds the domains that a commit in a Group changed and that readers do
		// not see yet: until the Group reveals them, a commit outside a Group commits
		// them again, or a delete reaches them.
		staged []staged
		// lastID is the last pointer id handed out.
		lastID uint64
		// rewrites counts the GC rewrites of each file.
		rewrites map[uint16]uint64
		sync.RWMutex
	}
	// persistHead is the position of the first pointer that the index file may not
	// hold. Guarded by mu.
	persistHead int
	deleteLock  sync.RWMutex
	totalSize   *atomic.Int64
}

// unprotectedStage records the domain at p.Start as readers see it until g reveals it,
// with the history change of the commit. old is the pointer that the commit replaced,
// and is not set for an insert. A nil g makes the domain visible at once. It returns
// the history change to report now.
func (idx *index) unprotectedStage(
	p pointer,
	old *pointer,
	g *Group,
	change historyChange,
) historyChange {
	if g == nil {
		return idx.unprotectedReveal(p.Start).then(change)
	}
	c := stagedCommit{
		group:   g,
		publish: g.published.Load() + 1,
		end:     p.End,
		size:    p.size,
		change:  change,
	}
	g.commits = append(g.commits, stagedDomain{idx: idx, start: p.Start})
	i := idx.unprotectedStaged(p.Start)
	if i < 0 {
		s := staged{start: p.Start, inserted: old == nil, commits: []stagedCommit{c}}
		if old != nil {
			s.end, s.size = old.End, old.size
		}
		idx.mu.staged = append(idx.mu.staged, s)
		return historyChange{}
	}
	s := &idx.mu.staged[i]
	if last := &s.commits[len(s.commits)-1]; last.group == g &&
		last.publish == c.publish {
		c.change = last.change.then(change)
		*last = c
		return historyChange{}
	}
	s.commits = append(s.commits, c)
	return historyChange{}
}

// unprotectedStaged returns the position in staged of the domain that starts at start,
// or -1.
func (idx *index) unprotectedStaged(start telem.TimeStamp) int {
	for i := range idx.mu.staged {
		if idx.mu.staged[i].start == start {
			return i
		}
	}
	return -1
}

// unprotectedReveal makes the domain that starts at start visible to readers as the
// index holds it. It returns the history change that waited for that, which the caller
// must report.
func (idx *index) unprotectedReveal(start telem.TimeStamp) historyChange {
	i := idx.unprotectedStaged(start)
	if i < 0 {
		return historyChange{}
	}
	var change historyChange
	for _, c := range idx.mu.staged[i].commits {
		change = change.then(c.change)
	}
	idx.unprotectedUnstage(i)
	return change
}

// unprotectedUnstage removes the domain at position i of staged.
func (idx *index) unprotectedUnstage(i int) {
	last := len(idx.mu.staged) - 1
	idx.mu.staged[i] = idx.mu.staged[last]
	idx.mu.staged[last] = staged{}
	idx.mu.staged = idx.mu.staged[:last]
}

// revealPublished drops the commits to the domain that starts at start that readers see
// now, oldest first, up to the first commit that they do not see. It returns the
// history change of the dropped commits, which the caller must report.
func (idx *index) revealPublished(start telem.TimeStamp) historyChange {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	i := idx.unprotectedStaged(start)
	if i < 0 {
		return historyChange{}
	}
	s := &idx.mu.staged[i]
	n := s.seen()
	if n == len(s.commits) {
		return idx.unprotectedReveal(start)
	}
	var change historyChange
	for _, c := range s.commits[:n] {
		change = change.then(c.change)
	}
	if n > 0 {
		s.inserted, s.end, s.size = false, s.commits[n-1].end, s.commits[n-1].size
		s.commits = slices.Delete(s.commits, 0, n)
	}
	return change
}

func (idx *index) report(change historyChange) {
	if change.ctx != nil {
		idx.notifyHistoryChange(change.ctx, change.tr)
	}
}

// unprotectedVisible returns the first domain that readers see, from position i in the
// direction of step, as readers see it, and the GC rewrite count of its file.
func (idx *index) unprotectedVisible(i, step int) (int, pointer, uint64, bool) {
	for ; i >= 0 && i < len(idx.mu.pointers); i += step {
		ptr := idx.mu.pointers[i]
		rewrites := idx.mu.rewrites[ptr.fileKey]
		if len(idx.mu.staged) == 0 {
			return i, ptr, rewrites, true
		}
		j := idx.unprotectedStaged(ptr.Start)
		if j < 0 {
			return i, ptr, rewrites, true
		}
		s := idx.mu.staged[j]
		switch n := s.seen(); {
		case n == len(s.commits):
			return i, ptr, rewrites, true
		case n > 0:
			ptr.End, ptr.size = s.commits[n-1].end, s.commits[n-1].size
			return i, ptr, rewrites, true
		case !s.inserted:
			ptr.End, ptr.size = s.end, s.size
			return i, ptr, rewrites, true
		}
	}
	return i, pointer{}, 0, false
}

// locate returns the domain in the index that is ptr, and the GC rewrite count of its
// file. found is false if a delete removed the domain or cut any bytes of ptr from it.
func (idx *index) locate(ptr pointer) (current pointer, rewrites uint64, found bool) {
	idx.read(func() {
		rewrites = idx.mu.rewrites[ptr.fileKey]
		i, exact := idx.unprotectedSearch(ptr.Start.SpanRange(0))
		if !exact {
			return
		}
		if p := idx.mu.pointers[i]; p.id == ptr.id && p.size >= ptr.size {
			current, found = p, true
		}
	})
	return current, rewrites, found
}

func (idx *index) unprotectedNextID() uint64 {
	idx.mu.lastID++
	return idx.mu.lastID
}

// insert adds a new pointer to the index, in g when g is not nil. When persist is true,
// the caller must persist the returned write.
func (idx *index) insert(
	ctx context.Context,
	p pointer,
	persist bool,
	g *Group,
) (preparedWrite, error) {
	_, span := idx.T.Bench(ctx, "domain/index.insert")
	idx.mu.Lock()
	defer span.End()

	insertAt := 0

	if p.fileKey == 0 {
		idx.mu.Unlock()
		idx.L.DPanic("fileKey must be set")
		return preparedWrite{}, span.Error(
			errors.New("inserted pointer cannot have key 0"),
		)
	}
	if len(idx.mu.pointers) != 0 {
		// Hot path optimization for appending to the end of the index.
		if idx.afterLast(p.Start) {
			insertAt = len(idx.mu.pointers)
		} else if !idx.beforeFirst(p.End) {
			i, overlap := idx.unprotectedSearch(p.TimeRange)
			if overlap {
				err := NewRangeWriteConflictError(
					p.TimeRange,
					idx.mu.pointers[i].TimeRange,
				)
				idx.mu.Unlock()
				return preparedWrite{}, span.Error(err)
			}
			insertAt = i + 1
		}
	}

	p.id = idx.unprotectedNextID()
	appended := insertAt == len(idx.mu.pointers)
	switch {
	case insertAt == 0:
		idx.mu.pointers = append([]pointer{p}, idx.mu.pointers...)
	case insertAt == len(idx.mu.pointers):
		idx.mu.pointers = append(idx.mu.pointers, p)
	default:
		idx.mu.pointers = slices.Insert(idx.mu.pointers, insertAt, p)
	}

	var change historyChange
	// The live stream carries domains added at the end.
	if !appended {
		change = historyChange{ctx: ctx, tr: p.TimeRange}
	}
	change = idx.unprotectedStage(p, nil, g, change)
	idx.totalSize.Add(int64(p.size))
	idx.persistHead = min(idx.persistHead, insertAt)
	var write preparedWrite
	if persist {
		write = idx.indexPersist.prepare(idx.persistHead)
	}
	idx.mu.Unlock()
	idx.report(change)
	return write, nil
}

// checkApart panics when a pointer from i to j ends before it starts, or when a pointer
// from i to j+1 starts before the one before it ends. A splice that wrote the pointers
// from i to j calls it. It checks only in a build with the invariants or race tag. The
// caller must hold idx.mu.
func (idx *index) checkApart(i, j int) {
	if !invariants.Enabled {
		return
	}
	ptrs := idx.mu.pointers
	for k := i; k <= j; k++ {
		if ptrs[k].End < ptrs[k].Start {
			panic(
				errors.Newf("domain pointer %d ends before it starts: %v", k, ptrs[k]),
			)
		}
	}
	for k := max(i, 1); k <= min(j+1, len(ptrs)-1); k++ {
		if ptrs[k-1].End > ptrs[k].Start {
			panic(errors.Newf(
				"domain pointers %d and %d are not sorted and apart: %v and %v",
				k-1,
				k,
				ptrs[k-1].TimeRange,
				ptrs[k].TimeRange,
			))
		}
	}
}

// persist writes the pointers that the index file may not hold. The caller must not
// hold mu.
func (idx *index) persist() error {
	idx.mu.Lock()
	write := idx.indexPersist.prepare(idx.persistHead)
	idx.mu.Unlock()
	return idx.run(write)
}

// run runs write. When an earlier write fails, it prepares and runs another write
// that restores the pointers the failed write left out. The caller must not hold mu.
func (idx *index) run(write preparedWrite) error {
	for {
		if err := write.run(); !errors.Is(err, errUncovered) {
			return err
		}
		idx.mu.Lock()
		write = idx.indexPersist.prepare(idx.persistHead)
		idx.mu.Unlock()
	}
}

func (idx *index) overlap(tr telem.TimeRange) bool {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	_, overlap := idx.unprotectedSearch(tr)
	return overlap
}

func (idx *index) timeRange() telem.TimeRange {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if len(idx.mu.pointers) == 0 {
		return telem.TimeRangeZero
	}
	return idx.mu.pointers[0].Start.Range(idx.mu.pointers[len(idx.mu.pointers)-1].End)
}

// update replaces the pointer that starts at p.Start, in g when g is not nil. When
// persist is true, the caller must persist the returned write.
func (idx *index) update(
	ctx context.Context,
	p pointer,
	persist bool,
	g *Group,
) (preparedWrite, error) {
	_, span := idx.T.Bench(ctx, "domain/index.update")
	idx.mu.Lock()

	defer span.End()

	if len(idx.mu.pointers) == 0 {
		// This should be inconceivable since update would not be called with no
		// pointers.
		idx.L.DPanic("cannot update a database with no domains")
		idx.mu.Unlock()
		return preparedWrite{}, span.Error(newRangeNotFoundError(p.TimeRange))
	}
	lastI := len(idx.mu.pointers) - 1
	updateAt := lastI
	if p.Start != idx.mu.pointers[lastI].Start {
		updateAt, _ = idx.unprotectedSearch(p.Start.SpanRange(0))
	}

	ptrs := idx.mu.pointers
	oldP := ptrs[updateAt]
	if oldP.Start != p.Start {
		// This is inconceivable since update would only be called via commit, and
		// commit should find the same pointer the writer has been writing to, which
		// must have the same Start timestamp. Unhandled race conditions might cause the
		// database to reach this inconceivable state.
		idx.L.DPanic("cannot update a pointer with a different start timestamp")
		idx.mu.Unlock()
		return preparedWrite{}, span.Error(newRangeNotFoundError(p.TimeRange))
	}
	overlapsWithNext := updateAt != len(ptrs)-1 &&
		ptrs[updateAt+1].OverlapsWith(p.TimeRange)
	overlapsWithPrev := updateAt != 0 && ptrs[updateAt-1].OverlapsWith(p.TimeRange)
	if overlapsWithPrev {
		err := NewRangeWriteConflictError(p.TimeRange, ptrs[updateAt-1].TimeRange)
		idx.mu.Unlock()
		return preparedWrite{}, span.Error(err)
	} else if overlapsWithNext {
		err := NewRangeWriteConflictError(p.TimeRange, ptrs[updateAt+1].TimeRange)
		idx.mu.Unlock()
		return preparedWrite{}, span.Error(err)
	}
	sizeDelta := int64(p.size) - int64(oldP.size)
	p.id = oldP.id
	idx.mu.pointers[updateAt] = p
	idx.totalSize.Add(sizeDelta)
	var change historyChange
	// The live stream carries commits to the last domain.
	if updateAt != lastI {
		change = historyChange{ctx: ctx, tr: oldP.End.Range(p.End)}
	}
	change = idx.unprotectedStage(p, &oldP, g, change)

	idx.persistHead = min(idx.persistHead, updateAt)
	var write preparedWrite
	if persist {
		write = idx.indexPersist.prepare(idx.persistHead)
	}
	idx.mu.Unlock()
	idx.report(change)
	return write, nil
}

func (idx *index) notifyHistoryChange(ctx context.Context, tr telem.TimeRange) {
	if idx.onHistoryChange != nil {
		idx.onHistoryChange(ctx, tr)
	}
}

func (idx *index) afterLast(ts telem.TimeStamp) bool {
	return ts.After(idx.mu.pointers[len(idx.mu.pointers)-1].End)
}

func (idx *index) beforeFirst(ts telem.TimeStamp) bool {
	return ts.Before(idx.mu.pointers[0].Start)
}

// searchLE returns the position of the domain that contains ts, or else of the closest
// domain before ts, and that domain. ok is false when there is none. One lock covers
// both, so a concurrent insert cannot shift the position off the domain.
func (idx *index) searchLE(
	ctx context.Context,
	ts telem.TimeStamp,
) (i int, ptr pointer, rewrites uint64, ok bool) {
	_, span := idx.T.Bench(ctx, "domain/index.searchLE")
	idx.read(func() {
		i, _ = idx.unprotectedSearch(ts.SpanRange(0))
		i, ptr, rewrites, ok = idx.unprotectedVisible(i, -1)
	})
	span.End()
	return i, ptr, rewrites, ok
}

// searchGE is searchLE for the closest domain after ts.
func (idx *index) searchGE(
	ctx context.Context,
	ts telem.TimeStamp,
) (i int, ptr pointer, rewrites uint64, ok bool) {
	_, span := idx.T.Bench(ctx, "domain/index.searchGE")
	idx.read(func() {
		var exact bool
		i, exact = idx.unprotectedSearch(ts.SpanRange(0))
		if !exact {
			if i == len(idx.mu.pointers) {
				i = -1
			} else {
				i += 1
			}
		}
		at := i
		i, ptr, rewrites, ok = idx.unprotectedVisible(i, 1)
		// Readers do not see the part of the domain that holds ts yet.
		if ok && exact && i == at && !ptr.End.After(ts) {
			i, ptr, rewrites, ok = idx.unprotectedVisible(i+1, 1)
		}
	})
	span.End()
	return i, ptr, rewrites, ok
}

// unprotectedSearch returns the position in the index of a domain that overlaps with
// the given time range. If there is no domain that contains tr, then the immediate
// previous domain with a smaller start timestamp than the end is returned. False is
// returned as the flag.
// If tr is before all domains, -1 is returned.
// If tr is after all domains, len(idx.mu.pointers) - 1 is returned.
func (idx *index) unprotectedSearch(tr telem.TimeRange) (int, bool) {
	if len(idx.mu.pointers) == 0 {
		return -1, false
	}
	start, end := 0, len(idx.mu.pointers)-1
	for start <= end {
		mid := (start + end) / 2
		ptr := idx.mu.pointers[mid]
		if ptr.OverlapsWith(tr) {
			return mid, true
		}
		if tr.Start.Before(ptr.Start) {
			end = mid - 1
		} else {
			start = mid + 1
		}
	}
	return end, false
}

// next returns the next domain after cur, a domain the caller has seen, and its
// position. While a domain that overlaps cur has the id of cur, next returns the first
// domain that starts at or after the start of cur and skips each such domain: cur after
// it grows, and what a delete left of it. Once a delete removed all of cur, next
// returns the first domain that overlaps cur or comes after it. It finds both under one
// lock, so a concurrent insert cannot shift one off the other. After next returns a
// domain written inside cur, the next step can return what remains of cur, which the
// caller has read.
func (idx *index) next(
	cur pointer,
) (i int, ptr pointer, rewrites uint64, ok bool) {
	idx.read(func() {
		lo := idx.unprotectedFirstEndAfter(cur.Start)
		if idx.unprotectedUnchanged(lo, cur) {
			i = lo + 1
		} else if _, remains := idx.unprotectedOverlap(lo, cur); remains {
			i, _ = slices.BinarySearchFunc(
				idx.mu.pointers,
				cur.Start,
				func(p pointer, start telem.TimeStamp) int {
					if p.Start >= start {
						return 1
					}
					return -1
				},
			)
		} else {
			i = lo
		}
		i, ptr, rewrites, ok = idx.unprotectedVisible(i, 1)
		for ok && ptr.Start < cur.End && ptr.id == cur.id {
			i, ptr, rewrites, ok = idx.unprotectedVisible(i+1, 1)
		}
	})
	return i, ptr, rewrites, ok
}

// prev returns the previous domain before cur, a domain the caller has seen, and its
// position. While a domain that overlaps cur has the id of cur, prev returns the last
// domain that ends at or before the end of cur and skips each such domain. Once a
// delete removed all of cur, prev returns the last domain that overlaps cur or comes
// before it. After prev returns a domain written inside cur, the next step can return
// what remains of cur, which the caller has read.
func (idx *index) prev(
	cur pointer,
) (i int, ptr pointer, rewrites uint64, ok bool) {
	idx.read(func() {
		lo := idx.unprotectedFirstEndAfter(cur.Start)
		if idx.unprotectedUnchanged(lo, cur) {
			i = lo
		} else if hi, remains := idx.unprotectedOverlap(lo, cur); remains {
			i, _ = slices.BinarySearchFunc(
				idx.mu.pointers,
				cur.End,
				func(p pointer, end telem.TimeStamp) int {
					if p.End > end {
						return 1
					}
					return -1
				},
			)
		} else {
			i = hi
		}
		i, ptr, rewrites, ok = idx.unprotectedVisible(i-1, -1)
		for ok && ptr.End > cur.Start && ptr.id == cur.id {
			i, ptr, rewrites, ok = idx.unprotectedVisible(i-1, -1)
		}
	})
	return i, ptr, rewrites, ok
}

// unprotectedFirstEndAfter returns the position of the first domain that ends after ts.
// The caller must hold idx.mu.
func (idx *index) unprotectedFirstEndAfter(ts telem.TimeStamp) int {
	i, _ := slices.BinarySearchFunc(
		idx.mu.pointers,
		ts,
		func(p pointer, ts telem.TimeStamp) int {
			if p.End > ts {
				return 1
			}
			return -1
		},
	)
	return i
}

// unprotectedUnchanged returns whether the domain at i is cur with the same bounds. The
// caller must hold idx.mu.
func (idx *index) unprotectedUnchanged(i int, cur pointer) bool {
	if i >= len(idx.mu.pointers) {
		return false
	}
	p := idx.mu.pointers[i]
	return p.id == cur.id && p.TimeRange == cur.TimeRange
}

// unprotectedOverlap scans the domains that overlap cur from lo, the first of them. It
// returns whether one of them has the id of cur, and else the position after the last
// of them. The caller must hold idx.mu.
func (idx *index) unprotectedOverlap(lo int, cur pointer) (hi int, remains bool) {
	ptrs := idx.mu.pointers
	for hi = lo; hi < len(ptrs) && ptrs[hi].Start < cur.End; hi++ {
		if ptrs[hi].id == cur.id {
			return hi, true
		}
	}
	return hi, false
}

func (idx *index) read(f func()) {
	idx.mu.RLock()
	f()
	idx.mu.RUnlock()
}

func (idx *index) close() error {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	idx.mu.pointers = nil
	idx.mu.staged = nil
	return idx.indexPersist.Close()
}
