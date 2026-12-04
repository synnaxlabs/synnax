// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium

import (
	"context"
	"math"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// pushDead takes dead, which the owner of the state pushes from its step, into cover,
// and unlinks on the executor each dead segment that the log covers and that no read
// may use.
func (e *engine) pushDead(dead []state.Dead) {
	e.cover.Lock()
	e.cover.dead = append(e.cover.dead, dead...)
	free := e.free()
	e.cover.Unlock()
	e.unlinkLater(free)
}

// covered unlinks, off the step of the log, the file of each dead segment whose record
// the log now covers and that no read may use.
func (e *engine) covered(sequence uint64) {
	e.cover.Lock()
	if sequence > e.cover.covered {
		e.cover.covered = sequence
		close(e.cover.advanced)
		e.cover.advanced = make(chan struct{})
	}
	free := e.free()
	e.cover.Unlock()
	e.unlinkLater(free)
}

// waitCovered returns once the log covers the entry of sequence, or with the error of
// ctx.
func (e *engine) waitCovered(ctx context.Context, sequence uint64) error {
	for {
		e.cover.Lock()
		covered, advanced := e.cover.covered, e.cover.advanced
		e.cover.Unlock()
		if sequence < covered {
			return nil
		}
		select {
		case <-advanced:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// noRead is the count of a slot whose view uses no load.
const noRead uint64 = math.MaxUint64

// lineCount is a count alone on its cache line. Its 128 bytes are a size class whose
// objects start on 128-byte boundaries, so stores to memory near it do not slow its
// loads.
type lineCount struct {
	atomic.Uint64
	_ [120]byte
}

// addSlot adds the slot of a view of a read, with noRead in it, and returns it. The
// view stores in it the oldest publish count that it uses, and free keeps each dead
// segment whose Count is past a count in a slot. Before its first State.Load, a view
// stores the count of the state in its slot. A segment that free took before that store
// has a Count at most one past the count, and Load waits out that request.
func (e *engine) addSlot() *lineCount {
	s := &lineCount{}
	s.Store(noRead)
	e.cover.Lock()
	defer e.cover.Unlock()
	e.cover.slots = append(e.cover.slots, s)
	return s
}

// dropSlot drops s, which addSlot returned, and unlinks on the executor each dead
// segment that the log covers and that no read may use after it.
func (e *engine) dropSlot(s *lineCount) {
	e.cover.Lock()
	i := slices.Index(e.cover.slots, s)
	if i < 0 {
		e.cover.Unlock()
		panic(errors.New("cesium: drop of a slot that the cover does not hold"))
	}
	e.cover.slots = slices.Delete(e.cover.slots, i, i+1)
	free := e.free()
	e.cover.Unlock()
	e.unlinkLater(free)
}

// moved unlinks on the executor each dead segment that a slot kept, after the slot
// moved from old to a later count. It takes the lock only when old was below the Count
// of a dead segment that only slots keep.
func (e *engine) moved(old uint64) {
	if old >= e.cover.blocked.Load() {
		return
	}
	e.cover.Lock()
	free := e.free()
	e.cover.Unlock()
	e.unlinkLater(free)
}

// free takes out of cover and returns each dead segment that the log covers and that no
// read may use: no read holds it, and no slot holds a count below its Count. The caller
// holds e.cover, and passes the result to unlink.
func (e *engine) free() []state.Dead {
	// blocked is already 0 while no segment is dead.
	if len(e.cover.dead) == 0 {
		return nil
	}
	// blocked rises before the scan, so a view that moves its slot after the scan read
	// it then loads a blocked past its old count, and calls free itself.
	var top uint64
	for _, d := range e.cover.dead {
		top = max(top, d.Count)
	}
	e.cover.blocked.Store(top)
	oldest := noRead
	for _, s := range e.cover.slots {
		oldest = min(oldest, s.Load())
	}
	var free []state.Dead
	waiting := e.cover.dead[:0]
	top = 0
	for _, d := range e.cover.dead {
		switch {
		case d.Sequence >= e.cover.covered || e.cover.held[d.Segment] > 0:
			waiting = append(waiting, d)
		case oldest < d.Count:
			waiting = append(waiting, d)
			top = max(top, d.Count)
		default:
			free = append(free, d)
			e.cover.unlinking[d.Key]++
		}
	}
	e.cover.dead = waiting
	e.cover.blocked.Store(top)
	return free
}

// cover holds the dead segments whose files wait until the log covers the record that
// took them out of the state, so no crash cuts that record while the file is gone, and
// until no read may use them. Every entry below covered is covered. Its lock is never
// held while waiting on the owner of the state or across an unlink. The push of the
// owner takes it to append and free, which do no I/O, so the owner never waits on a
// read or an unlink.
type cover struct {
	sync.Mutex
	covered uint64
	dead    []state.Dead
	// advanced is closed and replaced each time covered rises.
	advanced chan struct{}
	// slots holds the slot of each view of a read, and held counts the reads that froze
	// each segment.
	slots []*lineCount
	held  map[uint64]int
	// blocked is the highest Count of a dead segment that only slots keep, or 0. Reads
	// load it without the lock.
	blocked *lineCount
	// unlinking counts the unlinks of each key that have not ended: its segments that
	// free took, and the removal of its directory. unlinked is closed and replaced each
	// time an unlink ends.
	unlinking map[ChannelKey]int
	unlinked  chan struct{}
	// dropped holds the keys that a Drop took out of the state and whose directory has
	// not gone.
	dropped set.Set[ChannelKey]
}

func newCover() cover {
	return cover{
		advanced:  make(chan struct{}),
		held:      map[uint64]int{},
		blocked:   &lineCount{},
		unlinking: map[ChannelKey]int{},
		unlinked:  make(chan struct{}),
		dropped:   make(set.Set[ChannelKey]),
	}
}

// takeDir reports whether the directory of key is due: a Drop took key out of the
// state, and no segment of key is dead or in an unlink. When it is due, takeDir counts
// its removal as an unlink of key. The caller holds the lock.
func (c *cover) takeDir(key ChannelKey) bool {
	if !c.dropped.Contains(key) || c.unlinking[key] > 0 ||
		slices.ContainsFunc(c.dead, func(d state.Dead) bool { return d.Key == key }) {
		return false
	}
	c.unlinking[key] = 1
	return true
}

// ended wakes each wait after an unlink ends. The caller holds the lock.
func (c *cover) ended() {
	close(c.unlinked)
	c.unlinked = make(chan struct{})
}

// waitAll returns once no unlink is in flight, or with the error of ctx once ctx ends,
// also when no unlink is in flight.
func (c *cover) waitAll(ctx context.Context) error {
	return c.wait(ctx, func() bool { return len(c.unlinking) > 0 })
}

// wait returns once busy, which runs under the lock of c, reports false, or with the
// error of ctx.
func (c *cover) wait(ctx context.Context, busy func() bool) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		c.Lock()
		b, unlinked := busy(), c.unlinked
		c.Unlock()
		if !b {
			return nil
		}
		select {
		case <-unlinked:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// hold keeps the files of the segments of ch, a Channel that a read froze, until
// unhold.
func (e *engine) hold(ch *state.Channel) {
	e.cover.Lock()
	defer e.cover.Unlock()
	for seg := range ch.All() {
		e.cover.held[seg.ID]++
	}
}

// unhold drops a hold of the segments of ch, and unlinks on the executor each dead
// segment that the log covers and that no read may use after it.
func (e *engine) unhold(ch *state.Channel) {
	e.cover.Lock()
	for seg := range ch.All() {
		if e.cover.held[seg.ID]--; e.cover.held[seg.ID] == 0 {
			delete(e.cover.held, seg.ID)
		}
	}
	free := e.free()
	e.cover.Unlock()
	e.unlinkLater(free)
}

// unlinkLater unlinks dead, which free took, on the executor, then removes each
// directory that is due, and sends each failure to the error handler.
func (e *engine) unlinkLater(dead []state.Dead) {
	if len(dead) == 0 {
		return
	}
	e.exec(func() {
		dirs, err := e.unlink(dead)
		if err != nil {
			e.errorHandler(
				errors.Wrap(err, "failed to unlink the file of a dead segment"),
			)
		}
		for _, key := range dirs {
			if err = e.removeDir(key); err != nil {
				e.errorHandler(removeFailedError(key, err))
			}
		}
	})
}

// unlink closes the read handles of each segment of dead, which free took, and removes
// its file. It tries every removal, then ends the unlink of each segment, and returns
// the keys whose directory is due.
func (e *engine) unlink(dead []state.Dead) ([]ChannelKey, error) {
	errs := make([]error, 0, 2*len(dead))
	for _, d := range dead {
		errs = append(
			errs,
			e.closeHandle(d.Key, d.Segment),
			e.fs.Remove(segmentName(d.Key, d.Segment)),
		)
	}
	var dirs []ChannelKey
	e.cover.Lock()
	for _, d := range dead {
		if e.cover.unlinking[d.Key]--; e.cover.unlinking[d.Key] > 0 {
			continue
		}
		delete(e.cover.unlinking, d.Key)
		if e.cover.takeDir(d.Key) {
			dirs = append(dirs, d.Key)
		}
	}
	e.cover.ended()
	e.cover.Unlock()
	return dirs, errors.Join(errs...)
}

// dropDir removes the directory of key, which a Drop that the log covers took out of
// the state, once no segment of key is dead or in an unlink: at once, or after the last
// unlink. Until the directory goes, dropping reports true for key.
func (e *engine) dropDir(key ChannelKey) error {
	e.cover.Lock()
	e.cover.dropped.Add(key)
	due := e.cover.takeDir(key)
	e.cover.Unlock()
	if !due {
		return nil
	}
	return e.removeDir(key)
}

// removeDir removes the directory of key with the files in it, and ends its unlink,
// which takeDir counted. A key whose directory fails to go stays dropped until the next
// Open.
func (e *engine) removeDir(key ChannelKey) error {
	err := e.fs.Remove(keyToDirName(key))
	if err == nil {
		err = e.fs.SyncDir("")
	}
	e.cover.Lock()
	delete(e.cover.unlinking, key)
	if err == nil {
		e.cover.dropped.Remove(key)
	}
	e.cover.ended()
	e.cover.Unlock()
	return err
}

// dropping reports whether a Drop took key out of the state and its directory has not
// gone.
func (e *engine) dropping(key ChannelKey) bool {
	e.cover.Lock()
	defer e.cover.Unlock()
	return e.cover.dropped.Contains(key)
}
