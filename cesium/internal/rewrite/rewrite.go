// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package rewrite copies segments with many deleted samples, and old data files, to
// free their space, and paces background work.
package rewrite

import (
	"cmp"
	"context"
	"encoding/binary"
	"io"
	"slices"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/names"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/store"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// rewriteChunk is the most live stream bytes that one job of a rewrite copies, unless
// one variable-density sample is longer.
const rewriteChunk = 1 << 20

// lengthSize is the size of the length that starts a variable-density sample.
const lengthSize = 4

// errNoFit stops the first read of an encoding that takes more than its limit.
var errNoFit = errors.New("progressions do not fit")

// Compactor rewrites the candidates of the state, and the segments of the old data
// files of olds, into new segments that hold only their live bytes, one segment at a
// time. Each job of a rewrite runs on the executor: it reads, checks, and copies at
// most rewriteChunk live bytes of the old segment.
type Compactor struct {
	e *store.Engine
	// reads paces the bytes that the jobs read, and files the copies that free no
	// space. One that frees space makes its file at once.
	reads, files *Pacer
	// failed holds the segments whose file failed a read or a block check, which stay
	// out of the rewrites until the next open.
	failed set.Set[uint64]
	// tried is the last segment that a pass tried only to encode.
	tried uint64
	// unopened holds the candidates whose file failed to open since the last open of
	// it, so that each failure goes to the error handler once.
	unopened set.Set[uint64]
	olds     oldFiles
	rd       *segment.Reader
	buf      []byte
	job      rewrite
	step     func()
	stepped  chan error
}

// rewrite is the copy of an old segment into a new one.
type rewrite struct {
	old  state.Segment
	src  segment.Committed
	file io.ReaderAt
	// sink takes the live bytes of a read in order.
	sink func([]byte) error
	// ptrs are the pointers of the copy, at their offsets in the new segment.
	ptrs []log.Pointer
	// ptr is the pointer of the next live byte, done the bytes of it copied, and out
	// the live bytes of the read so far.
	ptr  int
	done int64
	out  int64
	// read counts the stream bytes that the jobs read.
	read int64
}

// NewCompactor returns the compactor of e. reads limits the bytes that it reads, and
// files the files that it makes. room returns the free space that a copy of an old data
// file may use, or is nil to copy none. threshold is the share of dead bytes from which
// an old data file goes first.
func NewCompactor(
	e *store.Engine,
	reads, files *Limiter,
	room func() telem.Size,
	threshold float32,
) *Compactor {
	c := &Compactor{
		e:        e,
		reads:    NewPacer(e.Clock, reads, nil),
		files:    NewPacer(e.Clock, files, nil),
		failed:   set.New[uint64](),
		unopened: set.New[uint64](),
		rd:       segment.NewReader(nil),
		buf:      make([]byte, rewriteChunk),
		stepped:  make(chan error, 1),
	}
	c.olds.room, c.olds.threshold = room, threshold
	c.step = func() { c.stepped <- c.copyChunk() }
	return c
}

// Run rewrites the candidates at its start and each time it is signaled, until ctx is
// done, then drops the rewrite in progress. It starts after the orphan pass, which
// would remove the file of a rewrite in progress. It returns before the state and the
// log stop, so a Replace in the log always ends.
func (c *Compactor) Run(ctx context.Context) {
	c.startOld()
	for ctx.Err() == nil {
		c.olds.short = false
		removals := c.e.Rewrites.Removals.Load()
		err := c.pass(ctx)
		if xfs.IsDiskFull(err) || c.olds.short {
			c.e.Rewrites.Starve(removals)
		}
		// A failed state returns its error from its own Run.
		if err != nil && ctx.Err() == nil && c.e.State.Err() == nil {
			c.e.ErrorHandler(err)
		}
		// The log takes no entry until the next open, so another copy would only fill
		// the disk.
		if errors.Is(err, log.ErrSyncFailed) {
			return
		}
		select {
		case <-ctx.Done():
		case <-c.e.Rewrites.Wake:
		}
	}
}

// errSourceFailed marks a failed read of the file of the segment that a rewrite copies.
// The next candidate does not meet it.
var errSourceFailed = errors.New("failed to read the file of the segment")

// unit is what one step of a pass copies: a candidate of the state, or old, an old data
// file, when it is not nil.
type unit struct {
	cand state.Candidate
	old  *oldData
	// rank orders the units, and size those of one rank: the bytes to copy, or zero for
	// a candidate that a rewrite only encodes.
	rank rank
	size telem.Size
}

// rank is the place of a unit in the order of a pass.
type rank int8

const (
	// reclaims is a unit whose copy frees enough space.
	reclaims rank = iota
	// encodesNext is a candidate that a rewrite only encodes, past the last one that a
	// pass tried, and encodes is each other one.
	encodesNext
	encodes
	// converts is an old data file whose copy frees too little space.
	converts
)

// files returns the number of files that the copy of u leaves.
func (u unit) files() int64 {
	if u.old != nil {
		return int64(len(u.old.segs))
	}
	return 1
}

// units returns candidates and the old data files that can go, in the order of a pass:
// first each one that a rewrite frees enough of, the one with the fewest live bytes
// first, then the candidates that a rewrite only encodes, in rising order of identity
// from the last one that a pass tried, then the other old data files, the one with the
// smallest copy first.
func (c *Compactor) units(candidates []state.Candidate) []unit {
	units := make([]unit, 0, len(candidates)+len(c.olds.files))
	for _, cand := range candidates {
		u := unit{cand: cand, rank: encodes}
		switch {
		case c.failed.Contains(cand.Segment.ID):
			continue
		case cand.Reclaimable:
			u.rank, u.size = reclaims, cand.Segment.Pointers.Size()
		case cand.Segment.ID > c.tried:
			u.rank = encodesNext
		}
		units = append(units, u)
	}
	c.e.Keys.RLock()
	defer c.e.Keys.RUnlock()
	for _, d := range c.olds.files {
		copied, ready := d.copied()
		switch {
		// Replace refuses a segment of a deleted key, such as a clock that the data of
		// other keys still uses.
		case !ready || c.e.DeleteRunning(d.Key):
		case c.olds.reclaimable(d, copied):
			units = append(units, unit{old: d, size: copied})
		default:
			units = append(units, unit{old: d, rank: converts, size: copied})
		}
	}
	slices.SortStableFunc(units, func(a, b unit) int {
		return cmp.Or(cmp.Compare(a.rank, b.rank), cmp.Compare(a.size, b.size))
	})
	return units
}

// pass rewrites the candidates of the state and the old data files, in the order of
// units. On a full disk, the copy of the first one needs the least space, and the space
// that it frees makes room for the next. The pass ends between two that free nothing
// once a signal waits, so that Run frees the space of a new delete first. The next pass
// goes on after the last candidate that it tried to encode, and wraps around, so a
// clock that deletes keep changing holds up no other. It ends at the first failure that
// the next one would meet too, such as a refused log write, at the first old data file
// that frees nothing and has no room, and at the end of ctx.
func (c *Compactor) pass(ctx context.Context) error {
	// Candidates returns after the state applied each of these changes, so refreshOld
	// reads them.
	changed := c.e.Rewrites.TakeChanged()
	candidates, err := c.e.State.Candidates()
	if err != nil {
		return err
	}
	c.refreshOld(changed)
	paced := false
	yields := func() bool { return paced && len(c.e.Rewrites.Wake) > 0 }
	for _, u := range c.units(candidates) {
		if u.old != nil && !c.olds.has(u.old) {
			continue
		}
		if u.rank != reclaims {
			// A new delete gets nothing from the wait, so look for one first.
			if yields() {
				return nil
			}
			if err = c.files.Pace(ctx, 0); err != nil {
				return err
			}
			if yields() {
				return nil
			}
			paced = true
			if u.rank == converts && u.size > c.olds.room() {
				// No later copy is smaller. The next removal of a file can make the
				// room.
				c.olds.short = true
				return nil
			}
			c.files.Limit.Reserve(u.files() * NewFileCost)
		}
		if u.old != nil {
			err = c.copyOld(ctx, u.old)
		} else {
			if u.rank != reclaims {
				c.tried = u.cand.Segment.ID
			}
			err = c.rewrite(ctx, u.cand)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// rewrite replaces cand with a copy of its live bytes, as replace does. It does nothing
// when the state no longer holds cand.
func (c *Compactor) rewrite(ctx context.Context, cand state.Candidate) error {
	count := c.e.Register()
	defer c.e.Unregister(count)
	if !holdsSegment(c.e, cand.Key, cand.Segment.ID) {
		c.unopened.Remove(cand.Segment.ID)
		return nil
	}
	_, err := c.replace(ctx, cand)
	return err
}

// replace copies the live bytes of cand into a new segment, then replaces cand with it,
// asks for the removal of the old file, and returns true. A candidate of encoding whose
// progressions do not fit, and that no rewrite frees enough of, gets a Kept mark in
// place of a copy. It does nothing when the file of cand fails to open. A stale Replace
// removes the new file and returns no error. A segment whose file fails a read or a
// block check goes to the error handler once and stays out of the rewrites until the
// next open. Any other error ends the pass. A Replace that the log refused and does not
// hold removes the new file too. After any other failure of a Replace the file stays,
// since the log can hold the Replace, and the next open removes it when the log does
// not. Call it between a register and its unregister, with a segment that is live after
// the register.
func (c *Compactor) replace(ctx context.Context, cand state.Candidate) (bool, error) {
	file, release := c.open(cand)
	if file == nil {
		return false, nil
	}
	defer release()
	id, err := c.e.State.NewID()
	if err != nil {
		return false, errors.Wrapf(err, "rewrite of segment %d failed", cand.Segment.ID)
	}
	r, encoded, err := c.copyLive(ctx, cand, id, file)
	if errors.Is(err, errSourceFailed) {
		c.skip(cand.Segment.ID, err)
		return false, nil
	}
	if err != nil {
		return false, errors.Wrapf(err, "rewrite of segment %d failed", cand.Segment.ID)
	}
	switch {
	case r == nil:
		err = c.e.State.Keep(cand.Segment)
	case encoded:
		err = c.e.State.Encode(cand.Key, r)
	default:
		err = c.e.State.Replace(cand.Key, r)
	}
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, state.ErrStale) && r == nil:
		return false, nil
	case errors.Is(err, state.ErrStale):
		return false, errors.Mark(c.remove(cand.Key, id), checkpoint.ErrCleanFailed)
	case errors.Is(err, state.ErrNotLogged) && r != nil:
		return false, errors.Join(
			errors.Wrapf(err, "rewrite of segment %d failed", cand.Segment.ID),
			errors.Mark(c.remove(cand.Key, id), checkpoint.ErrCleanFailed),
		)
	default:
		return false, errors.Wrapf(err, "rewrite of segment %d failed", cand.Segment.ID)
	}
}

// open holds the file of cand and returns it with the function that gives it back. A
// missing file keeps cand out of the rewrites until the next open. Any other failure
// can end before the next pass, so cand stays a candidate, and the failure goes to the
// error handler once until the file opens. Both return a nil file.
func (c *Compactor) open(cand state.Candidate) (io.ReaderAt, func()) {
	id := cand.Segment.ID
	file, err := c.e.Files.Hold(cand.Key, cand.Segment)
	if err != nil {
		switch {
		case errors.Is(err, place.ErrCorrupt):
			c.skip(id, err)
		case !c.unopened.Contains(id):
			c.unopened.Add(id)
			c.e.ErrorHandler(errors.Wrapf(
				err,
				"failed to open the file of segment %d, so a later pass tries it again",
				id,
			))
		}
		return nil, nil
	}
	c.unopened.Remove(id)
	return file.ReaderAt, file.Release
}

// skip keeps segment id out of the rewrites until the next open, and sends err to the
// error handler.
func (c *Compactor) skip(id uint64, err error) {
	c.failed.Add(id)
	failure := "a read"
	if errors.Is(err, place.ErrCorrupt) {
		failure = "a block check"
	}
	c.e.ErrorHandler(errors.Wrapf(
		err,
		"segment %d failed %s, so it is not rewritten until the next open",
		id,
		failure,
	))
}

// remove removes the file of segment id of key, which a failed rewrite made.
func (c *Compactor) remove(key channel.Key, id uint64) error {
	name := names.Segment(key, id)
	return errors.Wrapf(
		c.e.FS.Remove(name),
		"removal of the rewrite file %s failed",
		name,
	)
}

// logPointers returns the log records of ps and the count of the bytes they hold.
func logPointers(ps state.Pointers) (out []log.Pointer, live int64) {
	out = make([]log.Pointer, ps.Len())
	for i, p := range ps.All() {
		out[i] = log.Pointer{
			Length:    p.Length,
			Samples:   p.Samples,
			Alignment: uint64(p.Alignment),
			First:     int64(p.First),
			Last:      int64(p.Last),
		}
		live += int64(p.Length)
	}
	return out, live
}

// copyLive writes the live bytes of cand into the new segment id, and returns the
// Replace of cand by it, and whether the new segment holds progressions. A candidate of
// encoding is first written as version 2, which must take at most half of its live
// bytes. When that does not fit and no rewrite frees enough of cand, copyLive returns a
// nil Replace. Otherwise the copy is padded to whole blocks. A copy of a version 0
// segment has the version of new segments. The file of a returned Replace is synced,
// and each other file that copyLive writes is removed.
func (c *Compactor) copyLive(
	ctx context.Context,
	cand state.Candidate,
	id uint64,
	file io.ReaderAt,
) (*log.Replace, bool, error) {
	src, err := c.e.Files.CheckedCommitted(cand.Key, cand.Segment)
	if err != nil {
		return nil, false, errors.Mark(err, errSourceFailed)
	}
	c.job = rewrite{old: cand.Segment, src: src, file: file}
	var live int64
	c.job.ptrs, live = logPointers(cand.Segment.Pointers)
	defer func() {
		c.job = rewrite{}
		c.rd.Reset()
		// A sample longer than a job grows buf. Give that memory back.
		if len(c.buf) > rewriteChunk {
			c.buf = make([]byte, rewriteChunk)
		}
	}()
	if cand.Encodable {
		r, err := c.write(
			cand.Key,
			id,
			segment.ProgressionVersion,
			func(w *segment.Writer) (bool, error) { return c.encode(ctx, w, live/2) },
		)
		if err != nil {
			return nil, false, err
		}
		if r != nil || !cand.Reclaimable {
			return r, true, nil
		}
	}
	version := cand.Segment.Version
	if version == 0 {
		version = segment.VersionOf(cand.Segment.DataType)
	}
	r, err := c.write(
		cand.Key,
		id,
		version,
		func(w *segment.Writer) (bool, error) {
			if err := c.readLive(ctx, w.Write); err != nil {
				return false, err
			}
			return true, w.Pad()
		},
	)
	return r, false, err
}

// write creates the file of the new segment id of key at version, fills it with fill,
// and syncs it. It returns the Replace of the old segment of the rewrite in progress by
// it, or a nil Replace when fill reports that the result does not fit. It removes the
// file when it returns no Replace.
func (c *Compactor) write(
	key channel.Key,
	id uint64,
	version uint16,
	fill func(w *segment.Writer) (bool, error),
) (*log.Replace, error) {
	dst, err := c.e.Files.Create(key, id)
	if err != nil {
		return nil, err
	}
	cfg := c.job.src.Config
	cfg.ID, cfg.Version, cfg.Bare = id, version, false
	w, err := segment.NewWriter(dst, cfg)
	fits := false
	if err == nil {
		fits, err = fill(w)
	}
	if err == nil && fits {
		err = c.e.Files.Sync(dst)
	}
	if err = errors.Join(err, dst.Close()); err != nil || !fits {
		return nil, errors.Join(err, c.remove(key, id))
	}
	length, tailCRC := w.Commit()
	return &log.Replace{
		Old:      c.job.old.ID,
		New:      id,
		Length:   length,
		TailCRC:  tailCRC,
		Pointers: slices.Clone(c.job.ptrs),
	}, nil
}

// encode writes the stamps of the live pointers of the clock segment of the rewrite in
// progress to w as version 2, in two read passes. It reports false when the result
// would take more than limit stream bytes, or the stamps do not rise.
func (c *Compactor) encode(
	ctx context.Context,
	w *segment.Writer,
	limit int64,
) (bool, error) {
	enc := segment.NewEncoder(w, limit)
	err := c.readLive(ctx, func(p []byte) error {
		if err := enc.Add(p); err != nil {
			return err
		}
		if !enc.Fits() {
			return errNoFit
		}
		return nil
	})
	if errors.Is(err, errNoFit) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if fits, err := enc.Rewind(); err != nil || !fits {
		return false, err
	}
	if err = c.readLive(ctx, enc.Add); err != nil {
		return false, err
	}
	return true, enc.Close()
}

// readLive reads the live bytes of the old segment of the rewrite in progress, in jobs
// on the executor that the limiter paces, and gives them to sink in order. It sets the
// offset of each pointer of the copy to that of its first byte in this read.
func (c *Compactor) readLive(ctx context.Context, sink func([]byte) error) error {
	c.job.sink, c.job.ptr, c.job.done, c.job.out = sink, 0, 0, 0
	for c.job.ptr < len(c.job.ptrs) {
		read := c.job.read
		c.e.Exec(c.step)
		if err := <-c.stepped; err != nil {
			return err
		}
		if err := c.reads.Pace(ctx, c.job.read-read); err != nil {
			return err
		}
	}
	return nil
}

// copyChunk is one job of the rewrite in progress. It reads, checks, and copies the
// next live bytes of the old segment, up to rewriteChunk of them, or one whole
// variable-density sample that is longer.
func (c *Compactor) copyChunk() error {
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
			j.ptrs[j.ptr].Offset = uint32(j.out)
		}
		if err := j.sink(buf); err != nil {
			return err
		}
		j.out += int64(len(buf))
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

// holdsSegment reports whether the state holds segment id of key. After a register, the
// file of a segment that the state holds stays until the unregister.
func holdsSegment(e *store.Engine, key channel.Key, id uint64) bool {
	chs := []*state.Channel{nil}
	e.State.Load([]uint32{key}, chs)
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
