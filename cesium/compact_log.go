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
	"encoding/binary"
	"io"

	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// rewriteChunk is the most live stream bytes that one job of a rewrite copies, unless
// one variable-density sample is longer.
const rewriteChunk = 1 << 20

// lengthSize is the size of the length that starts a variable-density sample.
const lengthSize = 4

// compactor rewrites the candidates of the state into new segments that hold only their
// live bytes, one segment at a time. Each job of a rewrite runs on the executor: it
// reads, checks, and copies at most rewriteChunk live bytes of the old segment, and
// counts them in limit, the budget of the background reads.
type compactor struct {
	e     *engine
	limit *limiter
	wake  chan struct{}
	// failed holds the segments whose file failed a read or a block check, which stay
	// out of the rewrites until the next open.
	failed set.Set[uint64]
	// unopened holds the candidates whose file failed to open since the last open of
	// it, so that each failure goes to the error handler once.
	unopened set.Set[uint64]
	rd       *segment.Reader
	buf      []byte
	// job is the rewrite in progress.
	job     rewrite
	step    func()
	stepped chan error
	fire    func()
	fired   chan struct{}
}

// rewrite is the copy of an old segment into a new one.
type rewrite struct {
	old  state.Segment
	src  segment.Committed
	file io.ReaderAt
	w    *segment.Writer
	// ptrs are the pointers of the copy, at their offsets in the new segment.
	ptrs []log.Pointer
	// ptr is the pointer of the next live byte, and done the bytes of it copied.
	ptr  int
	done int64
	// read counts the stream bytes that the jobs read.
	read int64
}

func newCompactor(e *engine, limit *limiter) *compactor {
	c := &compactor{
		e:        e,
		limit:    limit,
		wake:     make(chan struct{}, 1),
		failed:   set.New[uint64](),
		unopened: set.New[uint64](),
		rd:       segment.NewReader(nil),
		buf:      make([]byte, rewriteChunk),
		stepped:  make(chan error, 1),
		fired:    make(chan struct{}, 1),
	}
	c.step = func() { c.stepped <- c.copyChunk() }
	c.fire = func() { c.fired <- struct{}{} }
	return c
}

// signal asks run to look for candidates, and returns at once.
func (c *compactor) signal() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// run rewrites the candidates at its start and each time it is signaled, until ctx is
// done, then drops the rewrite in progress. It starts after the orphan pass, which
// would remove the file of a rewrite in progress. It returns before the state and the
// log stop, so a Replace in the log always ends.
func (c *compactor) run(ctx context.Context) {
	for ctx.Err() == nil {
		err := c.pass(ctx)
		// A failed state returns its error from its own Run.
		if err != nil && ctx.Err() == nil && c.e.state.Err() == nil {
			c.e.errorHandler(err)
		}
		// The log takes no entry until the next open, so another copy would only fill
		// the disk.
		if errors.Is(err, log.ErrSyncFailed) {
			return
		}
		select {
		case <-ctx.Done():
		case <-c.wake:
		}
	}
}

// errSourceFailed marks a failed read of the file of the segment that a rewrite copies.
// The next candidate does not meet it.
var errSourceFailed = errors.New("failed to read the file of the segment")

// pass rewrites each candidate of the state. It ends at the first failure that the next
// candidate would meet too, such as a refused log write, and at the end of ctx.
func (c *compactor) pass(ctx context.Context) error {
	cands, err := c.e.state.Candidates()
	if err != nil {
		return err
	}
	for _, cand := range cands {
		if c.failed.Contains(cand.Segment.ID) {
			continue
		}
		if err = c.rewrite(ctx, cand); err != nil {
			return err
		}
	}
	return nil
}

// rewrite copies the live bytes of cand into a new segment, then replaces cand with it,
// and asks for the removal of the old file. It does nothing when the state no longer
// holds cand, or when its file fails to open. A stale Replace removes the new file and
// returns nil. A segment whose file fails a read or a block check goes to the error
// handler once and stays out of the rewrites until the next open. Any other error ends
// the pass. A Replace that the log refused and does not hold removes the new file too.
// After any other failure of a Replace the file stays, since the log can hold the
// Replace, and the next open removes it when the log does not.
func (c *compactor) rewrite(ctx context.Context, cand state.Candidate) error {
	count := c.e.register()
	defer c.e.unregister(count)
	if !c.e.holds(cand.Key, cand.Segment.ID) {
		c.unopened.Remove(cand.Segment.ID)
		return nil
	}
	file, release := c.open(cand)
	if file == nil {
		return nil
	}
	defer release()
	id, err := c.e.state.NewID()
	if err != nil {
		return errors.Wrapf(err, "rewrite of segment %d failed", cand.Segment.ID)
	}
	r, err := c.copyLive(ctx, cand, id, file)
	if errors.Is(err, errSourceFailed) {
		c.skip(cand.Segment.ID, err)
		return nil
	}
	if err != nil {
		return errors.Wrapf(err, "rewrite of segment %d failed", cand.Segment.ID)
	}
	err = c.e.state.Replace(r)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, state.ErrStale):
		return errors.Mark(c.remove(cand.Key, id), ErrCleanFailed)
	case errors.Is(err, state.ErrNotLogged):
		return errors.Join(
			errors.Wrapf(err, "rewrite of segment %d failed", cand.Segment.ID),
			errors.Mark(c.remove(cand.Key, id), ErrCleanFailed),
		)
	default:
		return errors.Wrapf(err, "rewrite of segment %d failed", cand.Segment.ID)
	}
}

// open holds the file of cand and returns it with the function that gives it back. A
// missing file keeps cand out of the rewrites until the next open. Any other failure
// can end before the next pass, so cand stays a candidate, and the failure goes to the
// error handler once until the file opens. Both return a nil file.
func (c *compactor) open(cand state.Candidate) (io.ReaderAt, func()) {
	id := cand.Segment.ID
	hs := c.e.readHandles(cand.Key, id)
	h := hs.take(c.e.budget, c.e.fs)
	file, err := h.Hold()
	if err != nil {
		hs.give(h)
		switch {
		case errors.Is(err, place.ErrCorrupt):
			c.skip(id, err)
		case !c.unopened.Contains(id):
			c.unopened.Add(id)
			c.e.errorHandler(errors.Wrapf(
				err,
				"failed to open the file of segment %d, so a later pass tries it again",
				id,
			))
		}
		return nil, nil
	}
	c.unopened.Remove(id)
	return file, func() {
		h.Release()
		hs.give(h)
	}
}

// skip keeps segment id out of the rewrites until the next open, and sends err to the
// error handler.
func (c *compactor) skip(id uint64, err error) {
	c.failed.Add(id)
	failure := "a read"
	if errors.Is(err, place.ErrCorrupt) {
		failure = "a block check"
	}
	c.e.errorHandler(errors.Wrapf(
		err,
		"segment %d failed %s, so it is not rewritten until the next open",
		id,
		failure,
	))
}

// remove removes the file of segment id of key, which a failed rewrite made.
func (c *compactor) remove(key ChannelKey, id uint64) error {
	name := segmentName(key, id)
	return errors.Wrapf(
		c.e.fs.Remove(name),
		"removal of the rewrite file %s failed",
		name,
	)
}

// copyLive copies the live bytes of cand from its file into the new segment id, syncs
// the new file, and returns the Replace of cand by it. It removes the file on an error.
func (c *compactor) copyLive(
	ctx context.Context,
	cand state.Candidate,
	id uint64,
	file io.ReaderAt,
) (*log.Replace, error) {
	dst, err := c.e.budget.CreateHeld(c.e.fs, segmentName(cand.Key, id))
	if err != nil {
		return nil, err
	}
	src := c.e.committed(cand.Key, cand.Segment)
	cfg := src.Config
	cfg.ID = id
	w, err := segment.NewWriter(dst, cfg)
	var ptrs []log.Pointer
	if err == nil {
		ptrs, err = c.copyJobs(
			ctx,
			rewrite{old: cand.Segment, src: src, file: file, w: w},
		)
	}
	if err == nil {
		err = c.e.budget.Sync([]*segment.Handle{dst})
	}
	if err = errors.Join(err, dst.Close()); err != nil {
		return nil, errors.Join(err, c.remove(cand.Key, id))
	}
	length, tailCRC := w.Commit()
	return &log.Replace{
		Old:      cand.Segment.ID,
		New:      id,
		Length:   length,
		TailCRC:  tailCRC,
		Pointers: ptrs,
	}, nil
}

// copyJobs runs the jobs of r on the executor, one at a time, and paces them by the
// limiter. It returns the pointers of the copy.
func (c *compactor) copyJobs(ctx context.Context, r rewrite) ([]log.Pointer, error) {
	r.ptrs = make([]log.Pointer, r.old.Pointers.Len())
	for i, p := range r.old.Pointers.All() {
		r.ptrs[i] = log.Pointer{
			Length:    p.Length,
			Samples:   p.Samples,
			Alignment: uint64(p.Alignment),
			First:     int64(p.First),
			Last:      int64(p.Last),
		}
	}
	c.job = r
	defer func() {
		c.job = rewrite{}
		c.rd.Reset()
		// A sample longer than a job grows buf. Give that memory back.
		if len(c.buf) > rewriteChunk {
			c.buf = make([]byte, rewriteChunk)
		}
	}()
	for c.job.ptr < len(c.job.ptrs) {
		read := c.job.read
		c.e.exec(c.step)
		if err := <-c.stepped; err != nil {
			return nil, err
		}
		if err := c.pace(ctx, c.job.read-read); err != nil {
			return nil, err
		}
	}
	return c.job.ptrs, nil
}

// copyChunk is one job of the rewrite in progress. It reads, checks, and copies the
// next live bytes of the old segment, up to rewriteChunk of them, or one whole
// variable-density sample that is longer.
func (c *compactor) copyChunk() error {
	j := &c.job
	used := 0
	for j.ptr < len(j.ptrs) && used < rewriteChunk {
		p := j.old.Pointers.At(j.ptr)
		buf := c.buf[:min(int64(p.Length)-j.done, int64(rewriteChunk-used))]
		at := int64(p.Offset) + j.done
		if err := c.rd.Read(j.file, j.src, buf, at); err != nil {
			return errors.Mark(err, errSourceFailed)
		}
		j.read += int64(len(buf))
		full := true
		if j.src.Variable {
			n := wholeSamples(buf)
			switch {
			case n == 0 && used > 0:
				return nil
			case n == 0:
				n = lengthSize + int(binary.LittleEndian.Uint32(buf))
				if n > len(c.buf) {
					c.buf = make([]byte, n)
				}
				if err := c.rd.Read(j.file, j.src, c.buf[:n], at); err != nil {
					return errors.Mark(err, errSourceFailed)
				}
				j.read += int64(n)
			}
			full = n == len(buf)
			buf = c.buf[:n]
		}
		if j.done == 0 {
			j.ptrs[j.ptr].Offset = uint32(j.w.Len())
		}
		if err := j.w.Write(buf); err != nil {
			return err
		}
		used += len(buf)
		if j.done += int64(len(buf)); j.done == int64(p.Length) {
			j.ptr, j.done = j.ptr+1, 0
		}
		if !full {
			return nil
		}
	}
	return nil
}

// wholeSamples returns the length of the whole variable-density samples at the start of
// b.
func wholeSamples(b []byte) int {
	n := 0
	for n+lengthSize <= len(b) {
		next := n + lengthSize + int(binary.LittleEndian.Uint32(b[n:]))
		if next > len(b) {
			break
		}
		n = next
	}
	return n
}

// pace counts n bytes that a job read in the limiter, and waits until the reads fit its
// rate. It returns the error of ctx once ctx is done, even when the reads fit at once.
func (c *compactor) pace(ctx context.Context, n int64) error {
	at := c.limit.reserve(n)
	if !at.After(c.e.clock.Now()) {
		return ctx.Err()
	}
	t := c.e.clock.RunAt(at, c.fire)
	select {
	case <-c.fired:
		return nil
	case <-ctx.Done():
	}
	if !t.Stop() {
		<-c.fired
	}
	return ctx.Err()
}

// holds reports whether the state holds segment id of key. After a register, the file
// of a segment that the state holds stays until the unregister.
func (e *engine) holds(key ChannelKey, id uint64) bool {
	chs := []*state.Channel{nil}
	e.state.Load([]uint32{key}, chs)
	if chs[0] == nil {
		return false
	}
	for seg := range chs[0].All() {
		if seg.ID == id {
			return true
		}
	}
	return false
}
