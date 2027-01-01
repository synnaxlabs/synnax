// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package rewrite frees disk space in the background: it encodes sealed segments, and
// copies segments with many deleted samples and old data files. It also paces
// background work.
package rewrite

import (
	"cmp"
	"context"
	"encoding/binary"
	"io"
	"math"
	"slices"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/names"
	"github.com/synnaxlabs/cesium/internal/pack"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/store"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

const (
	// rewriteChunk is the most live bytes that one job of a rewrite copies, unless one
	// variable-density sample is longer.
	rewriteChunk = 1 << 20
	// sampled is the number of blocks that a try packs in memory first.
	sampled = 64
	// growth is the number of seconds in which the grown part of the limits encodes the
	// segments that wait.
	growth = 1024
	// maxExcess is the most segments that get a Kept mark between two copies.
	maxExcess = 1024
)

// packedLimit returns the most stream bytes that live bytes of samples may take in
// packed blocks: they must save a fifth.
func packedLimit(live int64) int64 { return live / 5 * 4 }

// errNoFit stops an encoding that takes more than its limit.
var errNoFit = errors.New("the encoded samples do not fit")

// Compactor rewrites the candidates of the state, and the segments of the old data
// files of olds, into new segments that hold only their live samples, encoded when that
// saves enough, one segment at a time. Each job of a rewrite runs on the executor: it
// reads, checks, and copies at most rewriteChunk live bytes of the old segment.
type Compactor struct {
	e   *store.Engine
	cfg GCConfig
	// room returns the free space that a copy which frees too little may use.
	room func() telem.Size
	// reads paces the bytes that the jobs read, and files the copies whose segment no
	// delete made small enough. One of a segment that a delete did makes its file at
	// once.
	reads, files *Pacer
	// short is true once a copy of the pass had no room.
	short bool
	// yields is true once a signal ends the pass.
	yields bool
	// failed holds the segments whose file failed a read or a block check, which stay
	// out of the rewrites until the next open.
	failed set.Set[uint64]
	// unopened holds the candidates whose file failed to open since the last open of
	// it, so that each failure goes to the error handler once.
	unopened set.Set[uint64]
	olds     oldFiles
	rd       *segment.Reader
	buf      []byte
	job      rewrite
}

// rewrite is the copy of an old segment into a new one.
type rewrite struct {
	old  state.Segment
	src  segment.Committed
	file io.ReaderAt
	// sink takes the live bytes of a read in order, and chunk is the most of them that
	// one job reads.
	sink  func([]byte) error
	chunk int
	// ptrs are the pointers of the copy, at their offsets in the new segment.
	ptrs []log.Pointer
	// ptr is the pointer of the next live byte, done the bytes of it copied or skipped,
	// and out the live bytes of the read so far.
	ptr  int
	done int64
	out  int64
	// read counts the stream bytes that the jobs read.
	read int64
}

// NewCompactor returns the compactor of e, with a valid cfg. reads limits the bytes
// that it reads, and files the files that it makes. room returns the free space that a
// copy which frees too little space may use. It must return at once, and nil has room
// for each copy. The compactor copies the old data files when olds is true.
func NewCompactor(
	e *store.Engine,
	cfg GCConfig,
	reads, files *Limiter,
	room func() telem.Size,
	olds bool,
) *Compactor {
	if room == nil {
		room = func() telem.Size { return math.MaxInt64 }
	}
	return &Compactor{
		e:        e,
		cfg:      cfg,
		room:     room,
		reads:    NewPacer(e.Clock, reads),
		files:    NewPacer(e.Clock, files),
		failed:   set.New[uint64](),
		unopened: set.New[uint64](),
		rd:       segment.NewReader(nil),
		buf:      make([]byte, rewriteChunk),
		olds:     oldFiles{copies: olds, threshold: cfg.Threshold},
	}
}

// Run rewrites the candidates at its start and each time it is signaled, until ctx is
// done, then drops the rewrite in progress. It starts after the orphan pass, which
// would remove the file of a rewrite in progress. It returns before the state and the
// log stop, so a Replace in the log always ends.
func (c *Compactor) Run(ctx context.Context) {
	c.startOld()
	for ctx.Err() == nil {
		c.short = false
		removals := c.e.Rewrites.Removals.Load()
		err := c.pass(ctx)
		if xfs.IsDiskFull(err) || c.short {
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

// unit is what one step of a pass copies to free space: a candidate of the state, or
// old, an old data file, when it is not nil.
type unit struct {
	cand state.Candidate
	old  *oldData
	// size is the number of bytes to copy.
	size telem.Size
}

// units returns candidates and the old data files whose copies free enough space, the
// one with the smallest copy first, and then the other old data files that can go, in
// the same order.
func (c *Compactor) units(candidates []state.Candidate) (reclaims, converts []unit) {
	for _, cand := range candidates {
		if !c.failed.Contains(cand.Segment.ID) {
			reclaims = append(
				reclaims,
				unit{cand: cand, size: cand.Segment.Pointers.Size()},
			)
		}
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
			reclaims = append(reclaims, unit{old: d, size: copied})
		default:
			converts = append(converts, unit{old: d, size: copied})
		}
	}
	bySize := func(a, b unit) int { return cmp.Compare(a.size, b.size) }
	slices.SortStableFunc(reclaims, bySize)
	slices.SortStableFunc(converts, bySize)
	return reclaims, converts
}

// pass copies what frees enough space, then encodes the segments that wait, then copies
// the other old data files. On a full disk, the copy of the first one needs the least
// space, and the space that it frees makes room for the next. It ends at the first
// failure that the next copy would meet too, such as a refused log write, and at the
// end of ctx. It also ends between two copies that free too little once a signal waits,
// so that Run frees the space of a new delete first.
func (c *Compactor) pass(ctx context.Context) error {
	// Reclaimable returns after the state applied each of these changes, so refreshOld
	// reads them.
	changed := c.e.Rewrites.TakeChanged()
	candidates, err := c.e.State.Reclaimable()
	if err != nil {
		return err
	}
	c.refreshOld(changed)
	reclaims, converts := c.units(candidates)
	for _, u := range reclaims {
		if u.old == nil {
			err = c.rewrite(ctx, u.cand)
		} else if c.olds.has(u.old) {
			err = c.copyOld(ctx, u.old)
		}
		if err != nil {
			return err
		}
	}
	c.yields = false
	if ok, err := c.encodeWaiting(ctx); err != nil || !ok {
		return err
	}
	return c.convert(ctx, converts)
}

// turn waits until the files that the compactor made fit their limit. It returns false
// when the pass ends first, for a signal that came after the first copy of the pass
// that frees too little.
func (c *Compactor) turn(ctx context.Context) (bool, error) {
	signaled := func() bool { return c.yields && len(c.e.Rewrites.Wake) > 0 }
	// A new delete gets nothing from the wait, so look for one first.
	if signaled() {
		return false, nil
	}
	if err := c.files.Pace(ctx, 0); err != nil {
		return false, err
	}
	if signaled() {
		return false, nil
	}
	c.yields = true
	return true, nil
}

// encodeWaiting tries to encode each candidate of encoding once, the one that waits
// longest first, so one that deletes keep changing holds up no other. It leaves out
// those that have no room. It returns false when the pass ends before the last one.
// With encoding off, it only keeps the ones that wait under their limit.
func (c *Compactor) encodeWaiting(ctx context.Context) (bool, error) {
	w, err := c.boundWaiting(ctx)
	if err != nil || *c.cfg.EncodingDisabled {
		return err == nil, err
	}
	defer c.setRate(0)
	for range w.Segments {
		if ok, err := c.turn(ctx); err != nil || !ok {
			return false, err
		}
		cand, ok, err := c.e.State.NextEncodable()
		if err != nil {
			return false, err
		}
		if !ok {
			break
		}
		room := c.room()
		c.setRate(min(w.Live, room))
		switch {
		case c.failed.Contains(cand.Segment.ID):
		case packedLimit(int64(cand.Segment.Pointers.Size())) > int64(room):
			// The next removal of a file can make the room.
			c.short = true
		default:
			c.files.Limit.Reserve(NewFileCost)
			if err = c.rewrite(ctx, cand); err != nil {
				return false, err
			}
		}
		if room <= 0 {
			c.short = true
			break
		}
		if w, err = c.boundWaiting(ctx); err != nil {
			return false, err
		}
	}
	return true, nil
}

// boundWaiting keeps the records of the candidates of encoding, which stay in the head,
// under their limit: past it, those with the most pointers get a Kept mark, with no
// try. It returns the totals from before the marks.
func (c *Compactor) boundWaiting(ctx context.Context) (state.Waiting, error) {
	w, err := c.e.State.Waiting()
	if err != nil || w.Records <= c.cfg.Waiting {
		return w, err
	}
	// Free a little more, so that not each new candidate needs a search.
	excess, err := c.e.State.Excess(
		w.Records-c.cfg.Waiting+c.cfg.Waiting/256,
		maxExcess,
	)
	if err != nil {
		return w, err
	}
	for _, cand := range excess {
		if err = ctx.Err(); err != nil {
			return w, err
		}
		err = c.e.State.Keep(cand.Segment)
		if err != nil && !errors.Is(err, state.ErrStale) {
			return w, errors.Wrapf(err, "kept of segment %d failed", cand.Segment.ID)
		}
	}
	return w, nil
}

// setRate sets the limits of the background work for waiting bytes that wait for their
// encoding and have room. A Core that stores more than Rate would fall behind for good
// without it.
func (c *Compactor) setRate(waiting telem.Size) {
	rate := c.cfg.Rate + min(max(waiting, 0)/growth, c.cfg.MaxRate-c.cfg.Rate)
	c.reads.Limit.setRate(rate)
	c.files.Limit.setRate(rate)
}

// convert copies the old data files of units, which free too little space, until the
// first one that has no room.
func (c *Compactor) convert(ctx context.Context, units []unit) error {
	for _, u := range units {
		if !c.olds.has(u.old) {
			continue
		}
		if ok, err := c.turn(ctx); err != nil || !ok {
			return err
		}
		if u.size > c.room() {
			// No later copy is smaller. The next removal of a file can make the room.
			c.short = true
			return nil
		}
		c.files.Limit.Reserve(int64(len(u.old.segs)) * NewFileCost)
		if err := c.copyOld(ctx, u.old); err != nil {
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
// asks for the removal of the old file, and returns true. A candidate of encoding that
// no method shrinks enough, and that no rewrite frees enough of, gets a Kept mark in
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
	r, version, err := c.copyLive(ctx, cand, id, file)
	if errors.Is(err, errSourceFailed) {
		c.skip(cand.Segment.ID, err)
		return false, nil
	}
	if err != nil {
		return false, errors.Wrapf(err, "rewrite of segment %d failed", cand.Segment.ID)
	}
	if r == nil {
		err = c.e.State.Keep(cand.Segment)
	} else {
		err = c.e.State.Replace(cand.Key, version, r)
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

// copyLive writes the live samples of cand into the new segment id, and returns the
// Replace of cand by it, and the version of the new segment. A packed segment is packed
// again. A candidate of encoding is first encoded, unless encoding is off. When no
// method shrinks it enough and no rewrite frees enough of cand, copyLive returns a nil
// Replace. Otherwise the copy is raw, padded to whole blocks. The file of a returned
// Replace is synced, and each other file that copyLive writes is removed.
func (c *Compactor) copyLive(
	ctx context.Context,
	cand state.Candidate,
	id uint64,
	file io.ReaderAt,
) (*log.Replace, uint16, error) {
	src, err := c.e.Files.CheckedCommitted(cand.Key, cand.Segment)
	if err != nil {
		return nil, 0, errors.Mark(err, errSourceFailed)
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
	switch {
	case cand.Segment.Version == segment.PackedVersion:
		r, err := c.pack(
			ctx,
			cand.Key,
			id,
			segment.NewPacker,
			segment.MaxPackedSize(live),
		)
		return r, segment.PackedVersion, err
	case cand.Encodable && !*c.cfg.EncodingDisabled:
		r, version, err := c.encodeLive(ctx, cand, id, live)
		if err != nil || r != nil || !cand.Reclaimable {
			return r, version, err
		}
	}
	version := segment.VersionOf(cand.Segment.DataType)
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
	return r, version, err
}

// encodeLive writes the live samples of cand, live bytes, into the new segment id: as
// progressions when cand is a clock and they halve it, and else in packed blocks when
// those save a fifth. It returns a nil Replace when neither does, and for a clock that
// repeats a stamp.
func (c *Compactor) encodeLive(
	ctx context.Context,
	cand state.Candidate,
	id uint64,
	live int64,
) (*log.Replace, uint16, error) {
	newPacker := segment.NewPacker
	if cand.Key == cand.Segment.Clock {
		newPacker = segment.NewClockPacker
		r, err := c.write(
			cand.Key,
			id,
			segment.ProgressionVersion,
			func(w *segment.Writer) (bool, error) {
				return c.encodeStamps(ctx, w, live/2)
			},
		)
		if err != nil || r != nil {
			return r, segment.ProgressionVersion, err
		}
	}
	if ok, err := c.sample(ctx, live); err != nil || !ok {
		return nil, 0, err
	}
	r, err := c.pack(ctx, cand.Key, id, newPacker, packedLimit(live))
	return r, segment.PackedVersion, err
}

// sample reports whether some blocks of the rewrite in progress, spread evenly over its
// live bytes, save a fifth in packed blocks. It writes nothing, so a segment that
// packing does not shrink costs no copy. A segment with few blocks is not worth it.
func (c *Compactor) sample(ctx context.Context, live int64) (bool, error) {
	blocks := live / segment.BlockSize
	if blocks <= sampled {
		return true, nil
	}
	var (
		enc     pack.Encoder
		in, out []byte
		size    int64
		density = telem.DataTypeCode(c.job.old.DataType).DataType().Density()
	)
	c.job.start(segment.BlockSize, func(b []byte) error {
		in = append(in, b...)
		return nil
	})
	for i := range int64(sampled) {
		c.job.skipTo(i * blocks / sampled * segment.BlockSize)
		in = in[:0]
		if err := c.runJob(ctx, func() error {
			if err := c.copyChunk(); err != nil {
				return err
			}
			out, _ = enc.Encode(out[:0], in, int(density))
			size += int64(len(out))
			return nil
		}); err != nil {
			return false, err
		}
	}
	return size <= packedLimit(sampled*segment.BlockSize), nil
}

// pack writes the live samples of the rewrite in progress into the new segment id of
// key in packed blocks, through a packer of newPacker. It returns a nil Replace when
// they do not fit in limit stream bytes.
func (c *Compactor) pack(
	ctx context.Context,
	key channel.Key,
	id uint64,
	newPacker func(w *segment.Writer, limit int64) (*segment.Packer, error),
	limit int64,
) (*log.Replace, error) {
	return c.write(
		key,
		id,
		segment.PackedVersion,
		func(w *segment.Writer) (bool, error) {
			p, err := newPacker(w, limit)
			if err != nil {
				return false, err
			}
			if fits, err := c.readFitting(ctx, p); err != nil || !fits {
				return false, err
			}
			return p.Close()
		},
	)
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

// encodeStamps writes the stamps of the live pointers of the clock segment of the
// rewrite in progress to w as version 2, in two read passes. It reports false when the
// result would take more than limit stream bytes, or the stamps do not rise.
func (c *Compactor) encodeStamps(
	ctx context.Context,
	w *segment.Writer,
	limit int64,
) (bool, error) {
	enc := segment.NewProgressionEncoder(w, limit)
	if fits, err := c.readFitting(ctx, enc); err != nil || !fits {
		return false, err
	}
	if fits, err := enc.Rewind(); err != nil || !fits {
		return false, err
	}
	if err := c.readLive(ctx, enc.Add); err != nil {
		return false, err
	}
	return true, enc.Close()
}

// readFitting gives the live bytes of the rewrite in progress to enc, as readLive does,
// and reports false, without the rest of the read, once enc does not fit.
func (c *Compactor) readFitting(ctx context.Context, enc interface {
	Add(b []byte) error
	Fits() bool
},
) (bool, error) {
	err := c.readLive(ctx, func(b []byte) error {
		if err := enc.Add(b); err != nil {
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
	return err == nil, err
}

// start makes j read its live bytes from the first one, up to chunk of them a job, and
// give them to sink.
func (j *rewrite) start(chunk int, sink func([]byte) error) {
	j.chunk, j.sink, j.ptr, j.done, j.out = chunk, sink, 0, 0, 0
}

// skipTo moves j to live byte at, which it has not passed.
func (j *rewrite) skipTo(at int64) {
	for j.out < at {
		length := int64(j.ptrs[j.ptr].Length)
		n := min(at-j.out, length-j.done)
		j.out, j.done = j.out+n, j.done+n
		if j.done == length {
			j.ptr, j.done = j.ptr+1, 0
		}
	}
}

// runJob runs f, one job of the rewrite in progress, on the executor, and waits until
// the bytes that it read fit their limit.
func (c *Compactor) runJob(ctx context.Context, f func() error) error {
	read := c.job.read
	if err := c.e.ExecWait(f); err != nil {
		return err
	}
	return c.reads.Pace(ctx, c.job.read-read)
}

// readLive reads the live bytes of the old segment of the rewrite in progress, in jobs
// on the executor that the limiter paces, and gives them to sink in order. It sets the
// offset of each pointer of the copy to that of its first byte in this read.
func (c *Compactor) readLive(ctx context.Context, sink func([]byte) error) error {
	c.job.start(rewriteChunk, sink)
	for c.job.ptr < len(c.job.ptrs) {
		if err := c.runJob(ctx, c.copyChunk); err != nil {
			return err
		}
	}
	return nil
}

// copyChunk is one job of the rewrite in progress. It reads, checks, and copies the
// next live bytes of the old segment, up to the chunk of the job, or one whole
// variable-density sample that is longer. It unpacks those of a packed segment.
func (c *Compactor) copyChunk() error {
	j, read := &c.job, c.rd.Read
	if j.src.Version == segment.PackedVersion {
		read = c.rd.Unpack
	}
	used := 0
	for j.ptr < len(j.ptrs) && used < j.chunk {
		p := j.old.Pointers.At(j.ptr)
		buf := c.buf[:min(int64(p.Length)-j.done, int64(j.chunk-used))]
		at := int64(p.Offset) + j.done
		if err := read(j.file, j.src, buf, at); err != nil {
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
				n = segment.LengthSize + int(binary.LittleEndian.Uint32(buf))
				if n > len(c.buf) {
					c.buf = make([]byte, n)
				}
				if err := read(j.file, j.src, c.buf[:n], at); err != nil {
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
	for n+segment.LengthSize <= len(b) {
		next := n + segment.LengthSize + int(binary.LittleEndian.Uint32(b[n:]))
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
	ch := e.LoadChannel(key)
	if ch == nil {
		return false
	}
	for seg := range ch.All() {
		if seg.ID == id {
			return true
		}
	}
	return false
}
