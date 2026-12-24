// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package log

import (
	"context"
	"fmt"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/override"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
)

var (
	// errFull is the error of an entry that does not fit in the log file. Only deletes
	// and Restarts use the delete reserve at the end of the file.
	errFull = errors.New("log file is full")
	// ErrClosed is the error of an entry appended after Run starts to stop.
	ErrClosed = errors.New("log is closed")
	// ErrSyncFailed is the error of each entry after a failed sync of the log, or after
	// the log could not remove a next log whose header failed. Until the next start, it
	// is unknown whether the log holds the entries of the failed frame.
	ErrSyncFailed = errors.New("log sync failed")
)

// MinFileSizeAt returns the smallest log file at a delete reserve of reserve bytes, in
// which the switch at three quarters comes before the reserve stops a fenced entry.
func MinFileSizeAt(reserve int64) int64 { return 8 * reserve }

// EntryLimitAt returns the size of an entry that fits in one frame and in each log
// file at a delete reserve of reserve bytes: half the smallest log file, and at most a
// quarter of MaxFrame.
func EntryLimitAt(reserve int64) int64 {
	return min(MinFileSizeAt(reserve)/2, MaxFrame/4)
}

// Name returns the filename of the log of generation.
func Name(generation uint64) string { return fmt.Sprintf("%016x.log", generation) }

// Prepare makes the file of the log of generation in fs: size zeros, synced, with its
// entry in fs synced. When a write or the sync fails, it removes the file, so a full
// disk keeps no part of it.
func Prepare(fs xfs.FS, generation uint64, size int64) error {
	return errors.Wrap(prepare(fs, generation, size), "log create failed")
}

func prepare(fs xfs.FS, generation uint64, size int64) error {
	name := Name(generation)
	f, err := fs.Open(name, os.O_CREATE|os.O_RDWR|os.O_TRUNC)
	if err != nil {
		return err
	}
	if err = zero(f, size); err != nil {
		return errors.Join(err, f.Close(), fs.Remove(name))
	}
	if err = f.Close(); err != nil {
		return err
	}
	return fs.SyncDir("")
}

// zero writes size zeros to f and syncs it.
func zero(f xfs.File, size int64) error {
	zeros := make([]byte, min(size, 1<<20))
	for off := int64(0); off < size; off += int64(len(zeros)) {
		if _, err := f.WriteAt(
			zeros[:min(int64(len(zeros)), size-off)],
			off,
		); err != nil {
			return err
		}
	}
	return f.Sync()
}

// Config is the configuration of a log.
type Config struct {
	// FS is the root of the database.
	//
	// [REQUIRED]
	FS xfs.FS
	// Executor runs each step of the log owner: one batch of entries, or a mark. It
	// must run every function it gets. When it is nil, the owner runs each step on its
	// own goroutine.
	//
	// [OPTIONAL]
	Executor func(f func())
	// OnDurable gets the sequence and the records of each entry once its frame is
	// synced, in log order and before the entry's ack, on the step of the owner. It
	// must not block on the log.
	//
	// [REQUIRED]
	OnDurable func(sequence uint64, records []Record)
	// OnRefused gets the records of each entry that the log refuses and the error that
	// refuses it, before the entry's ack. The log calls it on its step, or on the
	// caller of Append for an entry refused at once. It must return at once. The log
	// does not hold the entry, unless the error wraps ErrSyncFailed.
	//
	// [REQUIRED]
	OnRefused func(records []Record, err error)
	// OnCovered gets a sequence below which every entry is covered: a frame or mark
	// after it is durable and shares no block with it, so no crash cuts it. It gets a
	// sequence after each sync, on the step of the owner, and must not block on the
	// log. A nil OnCovered gets nothing.
	//
	// [OPTIONAL]
	OnCovered func(sequence uint64)
	// OnFailed gets the first fault that fails the log, such as a failed sync, also
	// when no entry waits for it. It runs on the step of the owner, and must return at
	// once. A nil OnFailed gets nothing.
	//
	// [OPTIONAL]
	OnFailed func(err error)
	// Prepare asks for the file of the log of generation next and returns at once. The
	// hook later answers with Log.Prepared.
	//
	// [REQUIRED]
	Prepare func(next uint64)
	// PrepareRetry is the least time after the file of the next log fails, in its
	// Prepare or at its header, until the log asks for it again, as Prepared says.
	//
	// [OPTIONAL] Default: 1 second
	PrepareRetry time.Duration
	// Clock times PrepareRetry.
	//
	// [OPTIONAL] Default: xtime.Real
	Clock xtime.Clock
	// OnSwitched reports that the log of generation is live, after every entry of the
	// log before it went to OnDurable and before any entry of it does. It must return
	// at once.
	//
	// [REQUIRED]
	OnSwitched func(generation uint64)
	// DB is the identity of the database.
	//
	// [OPTIONAL]
	DB uint64
	// Generation is the generation of the log, from 1.
	//
	// [REQUIRED]
	Generation uint64
	// Sequence is the sequence of the first entry of the log, from 1.
	//
	// [REQUIRED]
	Sequence uint64
	// PrevCRC is the crc field of the last frame of the generation before, or 0.
	//
	// [OPTIONAL]
	PrevCRC uint32
	// DeleteReserve is the space at the end of the log file that only deletes and
	// Restarts may use, a whole number of blocks from MinDeleteReserve to
	// MaxDeleteReserve. Start and Resume refuse a log file smaller than MinFileSizeAt
	// of it, so a live log smaller than that does not resume at a larger reserve.
	//
	// [OPTIONAL] Default: DeleteReserve
	DeleteReserve int64
	// After closes once the log may stop. After the context of Run is done, the log
	// writes the entries that come until After closes, then stops. A nil After stops
	// the log as soon as the context is done.
	//
	// [OPTIONAL]
	After <-chan struct{}
}

// withDefaults returns c with each optional field that is not set at its default.
func (c Config) withDefaults() Config {
	c.PrepareRetry = override.Numeric(time.Second, c.PrepareRetry)
	c.Clock = override.Nil(xtime.Real, c.Clock)
	c.DeleteReserve = override.Numeric(int64(DeleteReserve), c.DeleteReserve)
	if c.After == nil {
		after := make(chan struct{})
		close(after)
		c.After = after
	}
	return c
}

// validate returns an error that wraps validate.ErrValidation when a field of c is not
// set or not valid.
func (c Config) validate() error {
	v := validate.New()
	v.NotNil("fs", c.FS)
	v.NotNil("on_durable", c.OnDurable)
	v.NotNil("on_refused", c.OnRefused)
	v.NotNil("prepare", c.Prepare)
	v.NotNil("on_switched", c.OnSwitched)
	v.Positive("generation", c.Generation)
	v.Positive("sequence", c.Sequence)
	v.Positive("prepare_retry", c.PrepareRetry)
	if !v.GreaterThanEq("delete_reserve", c.DeleteReserve, MinDeleteReserve) &&
		!v.LessThanEq("delete_reserve", c.DeleteReserve, MaxDeleteReserve) {
		v.MultipleOf("delete_reserve", c.DeleteReserve, BlockSize)
	}
	return v.Error()
}

type pending struct {
	entry   []byte
	records []Record
	fenced  bool
	done    chan result
}

type result struct {
	sequence uint64
	err      error
}

// Log appends entries to one log file. Each step of its owner writes every entry queued
// while the last sync ran as one frame. It is safe for concurrent use.
type Log struct {
	cfg  Config
	file xfs.File
	size int64
	gen  uint64
	wake chan struct{}
	mu   struct {
		sync.Mutex
		queue   []pending
		err     error
		closing bool
		// prepared is the newest generation whose file is ready, and prepareErr the
		// last failure of the next file, in its Prepare or at its header, at failedAt.
		prepared   uint64
		prepareErr error
		failedAt   time.Time
		// asked is true while the log waits for the answer to a Prepare that it asked
		// again after a failure.
		asked bool
		// switchAsked is true from a Switch until the next switch.
		switchAsked bool
		// sealRefused is true once the log refused an entry that holds a Seal.
		sealRefused bool
		// held is true while the queue holds entries that wait for the file of the
		// next log.
		held bool
	}
	// The fields below belong to the steps of the owner.
	step    func()
	stepped chan bool
	seq     uint64
	// lastSeq is the sequence of the last frame written, which a frame that starts in
	// its last block does not cover.
	lastSeq uint64
	prevCRC uint32
	prevEnd int64
	lastEnd int64
	markDue bool
	// idleAtAck is true when no entry was queued as write acked its last frame or
	// refused its last entry. An appender that appends again on its answer then still
	// gets the idle mark, so the layout of the log does not depend on which goroutine
	// runs first.
	idleAtAck bool
	// written is true once a frame with entries went to the live log.
	written bool
	// fencedFull is true once a fenced entry did not fit in this log file. The log then
	// refuses every later fenced entry in this file, so the durable entries stay a
	// prefix of the queue, and switches at the next entry once the next file is ready.
	// The rule holds within one file only.
	fencedFull bool
	buf        []byte
	wbuf       []byte
	frame      Frame
}

// Start writes both header copies of the prepared log of cfg, syncs it, and returns the
// log, ready for its first frame. The size of the file is the size of the log, a whole
// number of blocks of at least MinFileSizeAt of the delete reserve.
func Start(cfg Config) (*Log, error) {
	l, err := newLog(cfg)
	if err != nil {
		return nil, err
	}
	if err = l.open(cfg.Generation); err != nil {
		return nil, err
	}
	return l, nil
}

// Position is where the log that recovery read goes on.
type Position struct {
	// End is the end of the last valid frame.
	End int64
	// Sequence is the sequence of the next entry.
	Sequence uint64
	// PrevCRC is the crc field of the last valid frame.
	PrevCRC uint32
}

// Resume returns the log of cfg with its file as recovery left it, and writes nothing.
// Its first frame starts at the first block boundary at or after pos.End, so no block
// that holds a frame that recovery read is written again.
func Resume(cfg Config, pos Position) (*Log, error) {
	l, err := newLog(cfg)
	if err != nil {
		return nil, err
	}
	file, size, err := l.openFile(cfg.Generation)
	if err != nil {
		return nil, err
	}
	l.file, l.size = file, size
	l.seq, l.prevCRC = pos.Sequence, pos.PrevCRC
	l.prevEnd, l.lastEnd = pos.End, pos.End
	return l, nil
}

func newLog(cfg Config) (*Log, error) {
	cfg = cfg.withDefaults()
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	l := &Log{
		cfg:     cfg,
		gen:     cfg.Generation,
		wake:    make(chan struct{}, 1),
		stepped: make(chan bool, 1),
		seq:     cfg.Sequence,
		prevCRC: cfg.PrevCRC,
	}
	l.step = l.run
	return l, nil
}

// openFile opens the file of the log of generation and returns its size, a whole number
// of blocks of at least MinFileSizeAt of the delete reserve.
func (l *Log) openFile(generation uint64) (xfs.File, int64, error) {
	file, err := l.cfg.FS.Open(Name(generation), os.O_RDWR)
	if err != nil {
		return nil, 0, err
	}
	info, err := file.Stat()
	if err != nil {
		return nil, 0, errors.Join(err, file.Close())
	}
	size, least := info.Size(), MinFileSizeAt(l.cfg.DeleteReserve)
	if size < least || size%BlockSize != 0 {
		return nil, 0, errors.Join(errors.Wrapf(
			validate.ErrValidation,
			"log file of %d bytes is not a whole number of blocks of at least %d",
			size,
			least,
		), file.Close())
	}
	return file, size, nil
}

// open opens the prepared file of the log of generation, writes and syncs both copies
// of its header, and makes it the file that frames go to. A failed sync of the header
// returns an error that wraps ErrSyncFailed.
func (l *Log) open(generation uint64) error {
	file, size, err := l.openFile(generation)
	if err != nil {
		return err
	}
	h := Header{
		DB:         l.cfg.DB,
		Generation: generation,
		Sequence:   l.seq,
		Size:       uint64(size),
		PrevCRC:    l.prevCRC,
	}
	if err = WriteHeader(file, h); err == nil {
		if err = file.Sync(); err != nil {
			err = errors.Join(ErrSyncFailed, err)
		}
	}
	if err != nil {
		return errors.Join(err, file.Close())
	}
	l.file, l.size, l.gen = file, size, generation
	l.fencedFull, l.written = false, false
	l.prevCRC = h.CRC()
	l.prevEnd, l.lastEnd = FramesStart, FramesStart
	return nil
}

// Ack reports when an appended entry is durable.
type Ack struct{ done chan result }

// Wait returns the sequence of the entry once it is durable, or the error that kept it
// from being durable.
func (a Ack) Wait() (uint64, error) {
	r := <-a.done
	return r.sequence, r.err
}

// Append queues a copy of the bytes of e and its records, and returns at once. Entries
// reach the log in the order of their Append calls. An entry of deletes and Restarts
// alone may use the delete reserve at the end of the file. After a failed sync, every
// entry fails with that error until a restart. After a refused entry that holds a
// Commit, the caller must take back the segments of that Commit before it appends
// another Commit of them.
func (l *Log) Append(e *Entry) Ack {
	a := Ack{done: make(chan result, 1)}
	l.mu.Lock()
	if err := l.refusal(); err != nil {
		l.mu.Unlock()
		l.refused(e.records, err)
		a.done <- result{err: err}
		return a
	}
	l.mu.queue = append(l.mu.queue, pending{
		entry:   append([]byte(nil), e.Bytes()...),
		records: e.records,
		fenced:  e.fenced,
		done:    a.done,
	})
	l.mu.Unlock()
	l.signal()
	return a
}

// refuse reports the refusal of p with err to OnRefused, then to the ack of p.
func (l *Log) refuse(p pending, err error) {
	l.refused(p.records, err)
	p.done <- result{err: err}
}

// refused reports records, which the log refuses with err, to OnRefused, and notes a
// refused Seal for the last mark.
func (l *Log) refused(records []Record, err error) {
	if slices.ContainsFunc(records, func(r Record) bool {
		_, ok := r.(*Seal)
		return ok
	}) {
		l.mu.Lock()
		l.mu.sealRefused = true
		l.mu.Unlock()
	}
	l.cfg.OnRefused(records, err)
}

// refuseFit refuses p, which did not fit, with err and the last failure of the next log
// file, if any. An entry that is too large for an empty log gets err alone. When the
// flush of the entries ahead of p failed, it refuses p with failed alone. A refused
// fenced entry stops every later fenced entry until the next log file.
func (l *Log) refuseFit(p pending, err, failed error) {
	if failed != nil {
		l.refuse(p, failed)
		return
	}
	l.fencedFull = l.fencedFull || p.fenced
	if l.inside(p, FramesStart, int64(FrameHeaderSize+len(p.entry))) {
		l.mu.Lock()
		err = errors.Join(err, l.mu.prepareErr)
		l.mu.Unlock()
	}
	l.refuse(p, err)
}

// refusal returns the error that refuses a new entry. The caller holds l.mu.
func (l *Log) refusal() error {
	if l.mu.err != nil {
		return l.mu.err
	}
	if l.mu.closing {
		return ErrClosed
	}
	return nil
}

func (l *Log) signal() {
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

// Run asks for the file of the next log, then runs one step of the owner each time
// entries are queued. Once ctx is done, it goes on until
// After closes, then refuses new entries, writes the queued ones and a last mark, and
// closes the file. The mark is clean unless the log refused an entry that holds a Seal:
// the caller then holds that Seal in memory, so the next start's Restart must seal the
// segment. Run returns the error of the log when the log failed, and the error of the
// close of the file. A failed sync fails the log, whose queued and later entries fail
// with it, and Run goes on.
func (l *Log) Run(ctx context.Context) error {
	l.cfg.Prepare(l.gen + 1)
	var after <-chan struct{}
	done := ctx.Done()
	for {
		select {
		case <-done:
			done, after = nil, l.cfg.After
			continue
		case <-after:
			l.mu.Lock()
			l.mu.closing = true
			l.mu.Unlock()
		case <-l.wake:
		}
		if l.cfg.Executor == nil {
			l.step()
		} else {
			l.cfg.Executor(l.step)
		}
		if closing := <-l.stepped; closing {
			return errors.Join(l.failure(), l.file.Close())
		}
	}
}

// run is one step of the owner: it writes the queued entries, then a switch that a
// Switch asked for and a mark when the log is idle, or the last mark.
func (l *Log) run() {
	queue, closing := l.take()
	l.write(queue)
	if closing {
		l.mark(l.clean())
	} else {
		l.switchIfAsked()
		if l.markDue && l.markable() {
			l.mark(false)
		}
	}
	l.stepped <- closing
}

func (l *Log) take() ([]pending, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	queue := l.mu.queue
	l.mu.queue = nil
	return queue, l.mu.closing
}

// clean reports whether the last mark is clean: the log refused no Seal.
func (l *Log) clean() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return !l.mu.sealRefused
}

func (l *Log) idle() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.mu.queue) == 0 && !l.mu.closing
}

// markable reports whether the step may write the idle mark: the log was idle as it
// acked its last frame or refused its last entry, holds no entry for the next log, and
// is not closing.
func (l *Log) markable() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.idleAtAck && !l.mu.held && !l.mu.closing
}

// write writes queue as frames of at most MaxFrame bytes, one sync each, and acks each
// entry after the sync of its frame. When an entry does not fit while the file of the
// next log is not ready and no Prepare of it failed, write puts that entry and each
// later one back at the head of the queue, unanswered, for the step after Prepared.
func (l *Log) write(queue []pending) {
	l.mu.Lock()
	l.mu.held = false
	closing := l.mu.closing
	l.mu.Unlock()
	l.buf = l.buf[:0]
	b := batch{l: l, start: l.nextStart()}
	for i, p := range queue {
		if b.failed != nil {
			l.refuse(p, b.failed)
			continue
		}
		size := b.makeRoom(p)
		// A failed flush refuses each later entry, as one of them can commit after a
		// refused Commit of the same segments.
		if b.failed != nil {
			l.refuse(p, b.failed)
			continue
		}
		if err := l.fits(p, b.start, size); err != nil {
			// Each entry ahead of a refusal gets its answer first.
			b.flush()
			empty := int64(FrameHeaderSize + len(p.entry))
			if b.failed == nil && !closing && (!p.fenced || !l.fencedFull) &&
				l.inside(p, FramesStart, empty) && l.hold(queue[i:]) {
				return
			}
			// A full log writes no frame after the refusal, so only the idle mark
			// covers the frames before it.
			l.idleAtAck = l.idle()
			l.refuseFit(p, err, b.failed)
			continue
		}
		l.buf = append(l.buf, p.entry...)
		b.entries = append(b.entries, p)
	}
	b.flush()
}

// batch is the entries of the next frame of l, whose bytes are in the buffer of l.
type batch struct {
	l       *Log
	entries []pending
	// start is where the frame starts.
	start int64
	// failed is the error of the last frame, or of the switch to the next log.
	failed error
}

// flush writes the entries of b as one frame and answers them.
func (b *batch) flush() {
	if len(b.entries) == 0 {
		return
	}
	l := b.l
	l.frame = Frame{
		Count:    uint32(len(b.entries)),
		Sequence: l.seq,
		PrevCRC:  l.prevCRC,
		Entries:  l.buf,
	}
	if b.failed = l.writeFrame(b.start); b.failed != nil {
		for _, p := range b.entries {
			l.refuse(p, b.failed)
		}
	} else {
		for i, p := range b.entries {
			l.cfg.OnDurable(l.frame.Sequence+uint64(i), p.records)
		}
		l.idleAtAck = l.idle()
		for i, p := range b.entries {
			p.done <- result{sequence: l.frame.Sequence + uint64(i)}
		}
		l.markDue = true
	}
	b.entries, l.buf = b.entries[:0], l.buf[:0]
	b.start = l.nextStart()
}

// makeRoom flushes b when p does not fit in its frame, and switches to the next log
// when one is due and ready. It returns the size of the frame of b with p.
func (b *batch) makeRoom(p pending) int64 {
	l := b.l
	size := int64(FrameHeaderSize + len(l.buf) + len(p.entry))
	if size > MaxFrame {
		b.flush()
		size = int64(FrameHeaderSize + len(p.entry))
	}
	due := l.fencedFull || b.start+size > l.size/4*3
	if b.failed != nil || !due || size > MaxFrame {
		return size
	}
	if err := l.switchIfReady(b.flush); err != nil {
		b.failed = err
	}
	b.start = l.nextStart()
	return int64(FrameHeaderSize + len(l.buf) + len(p.entry))
}

// hold puts entries back at the head of the queue, unanswered, for the step after
// Prepared, and returns true. It returns false when a Prepare of the next log failed.
func (l *Log) hold(entries []pending) bool {
	l.mu.Lock()
	held := l.mu.prepareErr == nil
	if held {
		l.mu.held = true
		l.mu.queue = append(entries[:len(entries):len(entries)], l.mu.queue...)
	}
	// A Prepared after the switch of the caller saw no held entries.
	ready := l.mu.prepared > l.gen
	l.mu.Unlock()
	if held && ready {
		l.signal()
	}
	return held
}

// inside reports whether a frame of size bytes at start, which ends with entry p, stays
// inside the frame limit and the end limit of p.
func (l *Log) inside(p pending, start, size int64) bool {
	limit := l.size - 2*BlockSize
	if p.fenced {
		limit = l.size - l.cfg.DeleteReserve
	}
	return size <= MaxFrame && start+size <= limit
}

// fits returns an error that wraps errFull when a frame of size bytes at start, which
// ends with entry p, passes its end limit, or when p is fenced and a fenced entry did
// not fit in the log before it. An idle mark and the clean last mark must still fit
// after the frame.
func (l *Log) fits(p pending, start, size int64) error {
	if p.fenced && l.fencedFull {
		return errors.Wrapf(
			errFull,
			"log %d refuses each fenced entry after one that did not fit",
			l.gen,
		)
	}
	if !l.inside(p, start, size) {
		return errors.Wrapf(
			errFull,
			"an entry of %d bytes does not fit in log %d",
			len(p.entry),
			l.gen,
		)
	}
	return nil
}

// nextStart returns where the next frame with entries starts. It starts where the last
// frame ends, unless the block there holds a frame before the last one, which the last
// one's sync confirmed.
func (l *Log) nextStart() int64 {
	block := l.lastEnd &^ (BlockSize - 1)
	if l.lastEnd == block || l.prevEnd <= block {
		return l.lastEnd
	}
	return block + BlockSize
}

// writeFrame writes l.frame at start and syncs. A failed write, such as one on a full
// disk, refuses the frame, and the next frame writes at start again. A failed sync
// fails the log until a restart.
func (l *Log) writeFrame(start int64) error {
	if err := l.failure(); err != nil {
		return err
	}
	l.wbuf = l.frame.Append(l.wbuf[:0], l.cfg.DB, l.gen, uint64(start))
	b := l.wbuf
	if _, err := l.file.WriteAt(b, start); err != nil {
		return errors.Wrap(err, "log append failed")
	}
	if err := l.file.Sync(); err != nil {
		l.fail(errors.Join(ErrSyncFailed, err))
		return l.failure()
	}
	covered := l.frame.Sequence
	if start%BlockSize != 0 {
		covered = l.lastSeq
	}
	l.lastSeq = l.frame.Sequence
	l.seq += uint64(l.frame.Count)
	l.written = l.written || l.frame.Count > 0
	l.prevCRC = l.frame.CRC
	l.prevEnd, l.lastEnd = l.lastEnd, start+int64(len(b))
	if l.cfg.OnCovered != nil {
		l.cfg.OnCovered(covered)
	}
	return nil
}

// mark writes and syncs a frame with no entry at the next block boundary, which
// confirms every frame before it. It writes nothing when a recovery entry took the last
// block of the log.
func (l *Log) mark(clean bool) {
	l.frame = Frame{Sequence: l.seq, PrevCRC: l.prevCRC, Clean: clean}
	start := (l.lastEnd + BlockSize - 1) &^ (BlockSize - 1)
	if start+int64(l.frame.Size()) > l.size {
		return
	}
	if err := l.writeFrame(start); err == nil {
		l.markDue = false
	}
}

func (l *Log) failure() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.mu.err
}

// fail fails the log and every queued entry with err, a fault of its storage. The first
// failure of the log goes to OnFailed.
func (l *Log) fail(err error) {
	l.mu.Lock()
	first := l.mu.err == nil
	if first {
		l.mu.err = errors.Wrapf(
			err,
			"log %d failed, and no entry is durable until a restart",
			l.gen,
		)
	}
	failed, queue := l.mu.err, l.mu.queue
	l.mu.queue = nil
	l.mu.Unlock()
	for _, p := range queue {
		l.refuse(p, failed)
	}
	if first && l.cfg.OnFailed != nil {
		l.cfg.OnFailed(failed)
	}
}
