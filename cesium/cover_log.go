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

	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"go.uber.org/zap"
)

// coverFile is a file that a read may use, which cover removes once the log covers
// sequence and no read may use it: none holds it, and none registered a count below
// count.
type coverFile struct {
	name string
	// key is the key of a segment file, which the unlinks in flight of the key count,
	// or 0 for a part.
	key ChannelKey
	// segment is the identity of a segment file, whose read handles the removal closes
	// first, or 0 for a part, which no read handle holds.
	segment         uint64
	count, sequence uint64
}

// pushDead takes dead, which the owner of the state pushes from its step, into cover,
// and unlinks on the executor each dead segment that the log covers and that no read
// may use.
func (e *engine) pushDead(dead []state.Dead) {
	files := make([]coverFile, len(dead))
	for i, d := range dead {
		files[i] = coverFile{
			name:     segmentName(d.Key, d.Segment),
			key:      d.Key,
			segment:  d.Segment,
			count:    d.Count,
			sequence: d.Sequence,
		}
	}
	e.push(files)
}

// pushParts takes the part files of names, which no Load sees from count on, into
// cover. A head that is durable already drops them, so no log entry has to cover them.
func (e *engine) pushParts(names []string, count uint64) {
	files := make([]coverFile, len(names))
	for i, name := range names {
		files[i] = coverFile{name: name, count: count}
	}
	e.push(files)
}

// push takes files into cover, and unlinks on the executor each that the log covers
// and that no read may use.
func (e *engine) push(files []coverFile) {
	if len(files) == 0 {
		return
	}
	e.cover.Lock()
	e.cover.dead = append(e.cover.dead, files...)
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
	var free []coverFile
	if e.cover.reads[i].reads--; e.cover.reads[i].reads == 0 {
		e.cover.reads = slices.Delete(e.cover.reads, i, i+1)
		if i == 0 {
			free = e.free()
		}
	}
	e.cover.Unlock()
	e.unlinkLater(free)
}

// free takes out of cover and returns each file that the log covers and that no read
// may use: no read holds it or a count below that of the file. The caller holds
// e.cover, and passes the result to unlink.
func (e *engine) free() []coverFile {
	var free []coverFile
	waiting := e.cover.dead[:0]
	for _, f := range e.cover.dead {
		if f.sequence < e.cover.covered && e.cover.held[f.name] == 0 &&
			(len(e.cover.reads) == 0 || e.cover.reads[0].count >= f.count) {
			free = append(free, f)
			e.cover.unlinking[f.key]++
		} else {
			waiting = append(waiting, f)
		}
	}
	e.cover.dead = waiting
	return free
}

// waitUnlinks returns once busy, which runs under the lock of cover, reports no unlink
// in flight, or with the error of ctx.
func (e *engine) waitUnlinks(ctx context.Context, busy func() bool) error {
	for {
		e.cover.Lock()
		b, unlinked := busy(), e.cover.unlinked
		e.cover.Unlock()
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

// hold keeps the files of names, the segment and part files of a Channel that a read
// froze, until unhold.
func (e *engine) hold(names []string) {
	e.cover.Lock()
	defer e.cover.Unlock()
	for _, name := range names {
		e.cover.held[name]++
	}
}

// unhold drops a hold of names, and unlinks on the executor each file that the log
// covers and that no read may use after it.
func (e *engine) unhold(names []string) {
	e.cover.Lock()
	for _, name := range names {
		if e.cover.held[name]--; e.cover.held[name] == 0 {
			delete(e.cover.held, name)
		}
	}
	free := e.free()
	e.cover.Unlock()
	e.unlinkLater(free)
}

// unlinkLater unlinks files, which free took, on the executor, and logs the error of
// each file that it fails to remove.
func (e *engine) unlinkLater(files []coverFile) {
	if len(files) == 0 {
		return
	}
	e.exec(func() { e.unlink(files) })
}

// unlink closes the read handles of each segment file of files, which free took, and
// removes each file. It tries every removal, logs each that fails, and then ends the
// unlink of each file.
func (e *engine) unlink(files []coverFile) {
	for _, f := range files {
		var err error
		if f.segment != 0 {
			err = e.closeHandle(f.key, f.segment)
		}
		if err = errors.Join(err, e.fs.Remove(f.name)); err != nil {
			e.ins.L.Error(
				"failed to unlink the file of a dead segment",
				zap.Uint32("key", uint32(f.key)),
				zap.String("file", f.name),
				zap.Error(err),
			)
		}
	}
	e.cover.Lock()
	for _, f := range files {
		if e.cover.unlinking[f.key]--; e.cover.unlinking[f.key] == 0 {
			delete(e.cover.unlinking, f.key)
		}
	}
	close(e.cover.unlinked)
	e.cover.unlinked = make(chan struct{})
	e.cover.Unlock()
}
