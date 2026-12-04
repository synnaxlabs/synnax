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
	"cmp"
	"context"
	"slices"
	"sync"

	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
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

// readCount is a publish count that reads registered, with the number of them.
type readCount struct {
	count uint64
	reads int
}

// register registers the publish count of the state for a read, which then loads with
// State.Load, and returns it. Until unregister, cover keeps each dead segment whose
// Count is past the count. A segment that free took before the call has a Count at most
// one past it, and Load waits out that request.
func (e *engine) register() uint64 {
	e.cover.Lock()
	defer e.cover.Unlock()
	count := e.state.Count()
	if n := len(e.cover.reads); n > 0 && e.cover.reads[n-1].count == count {
		e.cover.reads[n-1].reads++
	} else {
		e.cover.reads = append(e.cover.reads, readCount{count: count, reads: 1})
	}
	return count
}

// unregister drops a read of count, which register returned, and unlinks on the
// executor each dead segment that the log covers and that no read may use after it.
func (e *engine) unregister(count uint64) {
	e.cover.Lock()
	i, found := slices.BinarySearchFunc(
		e.cover.reads,
		count,
		func(r readCount, c uint64) int { return cmp.Compare(r.count, c) },
	)
	if !found {
		e.cover.Unlock()
		panic(errors.Newf("cesium: unregister of count %d, which no read holds", count))
	}
	var free []state.Dead
	if e.cover.reads[i].reads--; e.cover.reads[i].reads == 0 {
		e.cover.reads = slices.Delete(e.cover.reads, i, i+1)
		if i == 0 {
			free = e.free()
		}
	}
	e.cover.Unlock()
	e.unlinkLater(free)
}

// free takes out of cover and returns each dead segment that the log covers and that no
// read may use: no read holds it or a count below that of the segment. The caller holds
// e.cover, and passes the result to unlink.
func (e *engine) free() []state.Dead {
	var free []state.Dead
	waiting := e.cover.dead[:0]
	for _, d := range e.cover.dead {
		if d.Sequence < e.cover.covered && e.cover.held[d.Segment] == 0 &&
			(len(e.cover.reads) == 0 || e.cover.reads[0].count >= d.Count) {
			free = append(free, d)
			e.cover.unlinking[d.Key]++
		} else {
			waiting = append(waiting, d)
		}
	}
	e.cover.dead = waiting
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
	// reads holds the publish counts that reads registered, in rising order, and
	// held counts the reads that froze each segment.
	reads []readCount
	held  map[uint64]int
	// unlinking counts the segments of each key that free took and whose unlink has
	// not ended. unlinked is closed and replaced each time an unlink ends.
	unlinking map[ChannelKey]int
	unlinked  chan struct{}
}

// waitKey returns once no unlink of a segment of key is in flight, or with the error of
// ctx once ctx ends, also when no unlink is in flight.
func (c *cover) waitKey(ctx context.Context, key ChannelKey) error {
	return c.wait(ctx, func() bool { return c.unlinking[key] > 0 })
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

// unlinkLater unlinks dead, which free took, on the executor, and sends a failure to
// the error handler.
func (e *engine) unlinkLater(dead []state.Dead) {
	if len(dead) == 0 {
		return
	}
	e.exec(func() {
		if err := e.unlink(dead); err != nil {
			e.errorHandler(
				errors.Wrap(err, "failed to unlink the file of a dead segment"),
			)
		}
	})
}

// unlink closes the read handles of each segment of dead, which free took, and removes
// its file. It tries every removal, and then ends the unlink of each segment.
func (e *engine) unlink(dead []state.Dead) error {
	errs := make([]error, 0, 2*len(dead))
	for _, d := range dead {
		errs = append(
			errs,
			e.closeHandle(d.Key, d.Segment),
			e.fs.Remove(segmentName(d.Key, d.Segment)),
		)
	}
	e.cover.Lock()
	for _, d := range dead {
		if e.cover.unlinking[d.Key]--; e.cover.unlinking[d.Key] == 0 {
			delete(e.cover.unlinking, d.Key)
		}
	}
	close(e.cover.unlinked)
	e.cover.unlinked = make(chan struct{})
	e.cover.Unlock()
	return errors.Join(errs...)
}
