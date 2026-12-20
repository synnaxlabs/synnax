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
	"bytes"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/meta"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
)

// recovery reads a root on the pointer log: the newest head that passes its checks,
// then every log entry after it, in log order.
type recovery struct {
	fs xfs.FS
	// logSize is the size of each new log file.
	logSize int64
	// heads and logs are the generations of the head and log files in the listing taken
	// at open.
	heads, logs []uint64
	// db is the identity of the database, and head the header of the head in use.
	db   uint64
	head checkpoint.Header
	// held is the database identity that the caller holds, or 0 when it holds none.
	held uint64
	// readOnly is true for a repair, whose head pick removes no incomplete head.
	readOnly bool
	// parts are the parts that head names. A replay of a Tombstone or a Check reads
	// them.
	parts *checkpoint.Index
	// headless is set for a repair of a root where no head passes.
	headless *headless
	// covered is the sequence of the last entry that the head of a repair covers. gaps
	// and lost hold the gaps and the lost logs of its last walk, in log order.
	covered uint64
	gaps    []gap
	lost    []lostLog
	// gen is the generation of the newest log, size the size of its file, and fresh is
	// true when it holds no header yet. logHeader is its header.
	gen       uint64
	size      int64
	fresh     bool
	logHeader log.Header
	// first is the sequence of the first entry of the newest log, and pos is where it
	// goes on.
	first uint64
	pos   log.Position
	// clean is true when the last valid frame is a clean mark.
	clean bool
	// preparing is true while the file of the next log can be cut short, and switched
	// once the next log is live, so that a retry of restart goes on from there.
	preparing, switched bool
	// last is the last valid frame of the newest log and its offset, which recovery
	// writes again. It is empty when that log holds no frame.
	last    []byte
	lastOff int64
	// buf holds the log that replay reads, and following the log after it.
	buf, following []byte
	dec            log.Decoder
}

// list sorts the head and log files of the root, and reports whether a channel
// directory of the old layout exists.
func (r *recovery) list() (old bool, err error) {
	infos, err := r.fs.List("")
	if err != nil {
		return false, err
	}
	for _, info := range infos {
		name := info.Name()
		if info.IsDir() {
			if _, err := dirNameToKey(name); err != nil {
				continue
			}
			if ok, err := r.fs.Exists(name + "/" + meta.File); err != nil {
				return false, err
			} else if ok {
				old = true
			}
			continue
		}
		if g, ok := numberOf(name, ".head"); ok {
			r.heads = append(r.heads, g)
		} else if g, ok := numberOf(name, ".log"); ok {
			r.logs = append(r.logs, g)
		}
	}
	slices.Sort(r.heads)
	slices.Sort(r.logs)
	return old, nil
}

// numberOf parses the number of a file named by 16 hex digits and suffix: the
// generation of a head or a log, or the identity of a segment.
func numberOf(name, suffix string) (uint64, bool) {
	hex, ok := strings.CutSuffix(name, suffix)
	if !ok || len(hex) != 16 {
		return 0, false
	}
	g, err := strconv.ParseUint(hex, 16, 64)
	return g, err == nil
}

// newest returns the last of the sorted generations gs, or 0 when there is none.
func newest(gs []uint64) uint64 {
	if len(gs) == 0 {
		return 0
	}
	return gs[len(gs)-1]
}

// pickHead takes the newest head that passes without reading its parts, and removes
// each newer head that is not complete, unless r is read only. It returns nil when the
// root holds no head that passes and may start as a new database: at most an incomplete
// head 1, a log 1 that is missing or holds only zeros, and no part, segment, or check
// file. For any other root whose heads are all incomplete or corrupt, it returns an
// error that wraps place.ErrCorrupt. When the head names a database other than the one
// that r holds, it returns ErrIdentity before it changes any file, since an undo that a
// crash cut short can have renamed the parts.
func (r *recovery) pickHead() (*state.Snapshot, error) {
	var incomplete []uint64
	for _, g := range slices.Backward(r.heads) {
		h, s, err := checkpoint.Read(r.fs, g)
		switch {
		case errors.Is(err, checkpoint.ErrIncomplete):
			incomplete = append(incomplete, g)
			continue
		case errors.Is(err, place.ErrCorrupt):
			continue
		case err != nil:
			return nil, err
		}
		if h.DB != r.held {
			return nil, identityError(h.DB, r.held)
		}
		if r.readOnly {
			incomplete = nil
		}
		for _, gen := range incomplete {
			if err := r.fs.Remove(checkpoint.Name(gen)); err != nil {
				return nil, err
			}
		}
		if len(incomplete) > 0 {
			if err := r.fs.SyncDir(""); err != nil {
				return nil, err
			}
		}
		r.db, r.head = h.DB, h
		r.parts = checkpoint.NewIndex(h, s)
		return s, nil
	}
	unused, err := r.unused(incomplete)
	if err != nil || unused {
		return nil, err
	}
	return nil, errors.Wrapf(
		place.ErrCorrupt,
		"no head of the database passes its checks: generations %v, with logs %v",
		r.heads,
		r.logs,
	)
}

// identityError returns the ErrIdentity of a root whose head names database db, to a
// caller that holds identity held.
func identityError(db, held uint64) error {
	if held == 0 {
		return errors.Wrapf(
			ErrIdentity,
			"the root holds database %016x, and the caller holds no identity",
			db,
		)
	}
	return errors.Wrapf(
		ErrIdentity,
		"the root holds database %016x, and the caller holds %016x",
		db,
		held,
	)
}

// unused reports whether a root whose heads are all incomplete holds no database: at
// most head 1, and log 1 with only zeros. A create writes log 1 as zeros, then head 1,
// then the header of log 1, so a crash that cuts it short leaves no more than that.
// Such a root that holds a part or a segment file lost its heads and logs, and unused
// returns an error that wraps place.ErrCorrupt.
func (r *recovery) unused(incomplete []uint64) (bool, error) {
	later := func(g uint64) bool { return g > 1 }
	if len(incomplete) < len(r.heads) || slices.ContainsFunc(r.heads, later) ||
		slices.ContainsFunc(r.logs, later) {
		return false, nil
	}
	b, _, err := r.read(1)
	if err != nil {
		return false, err
	}
	unused, err := r.zeros(b, 1, 0)
	if err != nil || !unused {
		return false, err
	}
	name, err := r.dataFile()
	if err != nil {
		return false, err
	}
	if name != "" {
		return false, errors.Mark(errors.Wrapf(
			place.ErrCorrupt,
			"the root holds %s, and the heads and logs of its database are lost",
			name,
		), errHeadsLost)
	}
	return true, nil
}

// errHeadsLost marks the error of a root that holds a part or a segment file and no
// head or log of its database.
var errHeadsLost = errors.New("the heads and logs of the database are lost")

// dataFile returns the name of a file that only a running database makes, or no name
// when the root holds none: a part, or a segment or check file of a channel directory.
func (r *recovery) dataFile() (string, error) {
	infos, err := r.fs.List("")
	if err != nil {
		return "", err
	}
	for _, info := range infos {
		name := info.Name()
		if !info.IsDir() {
			if _, ok := numberOf(name, ".part"); ok {
				return name, nil
			}
			continue
		}
		if _, err = dirNameToKey(name); err != nil {
			continue
		}
		files, err := r.fs.List(name)
		if err != nil {
			return "", err
		}
		for _, file := range files {
			if segmentFile(file.Name()) {
				return name + "/" + file.Name(), nil
			}
		}
	}
	return "", nil
}

// zeros reports whether b, the bytes of the log of generation, holds only zeros from
// off on. One read can be wrong either way, so it reads them again until two reads
// agree.
func (r *recovery) zeros(b []byte, generation uint64, off int64) (bool, error) {
	if off >= int64(len(b)) {
		return true, nil
	}
	b = b[off:]
	for yes, no := 0, 0; ; {
		// Count is much faster than a loop over the 64 MiB of a log.
		if bytes.Count(b, []byte{0}) == len(b) {
			yes++
		} else {
			no++
		}
		if yes == 2 || no == 2 {
			return yes == 2, nil
		}
		if err := r.reread(generation, b, off); err != nil {
			return false, err
		}
	}
}

// newestHead returns the header of the newest head that passes its checks, and false
// when none passes. It passes over a head whose read gives an error of skip too.
func (r *recovery) newestHead(skip ...error) (checkpoint.Header, bool, error) {
	skip = append(skip, checkpoint.ErrIncomplete, place.ErrCorrupt)
	for _, g := range slices.Backward(r.heads) {
		h, _, err := checkpoint.Read(r.fs, g)
		if err == nil {
			return h, true, nil
		}
		if !errors.IsAny(err, skip...) {
			return checkpoint.Header{}, false, err
		}
	}
	return checkpoint.Header{}, false, nil
}

// logEmpty reports whether the log of generation holds no frame, from the identity in
// its own header, since no head names one.
func (r *recovery) logEmpty(generation uint64) (bool, error) {
	b, ok, err := r.read(generation)
	if err != nil {
		return false, err
	}
	if !ok {
		return true, nil
	}
	db, ok := log.HeaderDB(b)
	if !ok {
		return true, nil
	}
	if _, _, ok = r.header(b, db, generation); !ok {
		return true, nil
	}
	_, err = log.DecodeFrame(b[log.FramesStart:], db, generation, log.FramesStart)
	return err != nil, nil
}

// identity returns the identity of the database whose heads and logs r lists, and the
// name of the file it read it from: the newest head that passes its checks, else the
// newest log whose header passes. A file of a format that only a newer version reads
// does not pass. It returns 0 and no name when none passes.
func (r *recovery) identity() (uint64, string, error) {
	h, ok, err := r.newestHead(checkpoint.ErrUnknown)
	if err != nil {
		return 0, "", err
	}
	if ok {
		return h.DB, checkpoint.Name(h.Generation), nil
	}
	b := make([]byte, log.FramesStart)
	for _, g := range slices.Backward(r.logs) {
		clear(b)
		if err := r.reread(g, b, 0); err != nil {
			return 0, "", err
		}
		if db, ok := log.HeaderDB(b); ok {
			if _, _, ok = r.header(b, db, g); ok {
				return db, log.Name(g), nil
			}
		}
	}
	return 0, "", nil
}

// checkLogs returns an error that wraps place.ErrCorrupt when the log of the newest
// head that passes, or a log after it, is lost: recovery would stop before it, and lose
// each later entry with no error. It changes no file, so the next open refuses too.
func (r *recovery) checkLogs() error {
	if len(r.heads) == 0 {
		return nil
	}
	// The log of the oldest head names the database too, so a root that lost no log
	// costs no read of a head.
	oldest, b := r.heads[0], make([]byte, log.HeaderSize)
	if slices.Contains(r.logs, oldest) {
		if err := r.reread(oldest, b, 0); err != nil {
			return err
		}
	}
	db, _ := log.HeaderDB(b)
	lost, err := r.lostLog(oldest, db)
	if err != nil || lost == 0 {
		return err
	}
	// A switch removes the logs before the head that it keeps, so a missing log before
	// the head in use is not lost.
	h, ok, err := r.newestHead()
	if err != nil || !ok {
		return err
	}
	// An undo that stopped after it renamed the logs leaves the heads of another
	// database, which pickHead would refuse.
	if h.DB != r.held {
		return identityError(h.DB, r.held)
	}
	if lost, err = r.lostLog(h.Generation, h.DB); err != nil || lost == 0 {
		return err
	}
	return errors.Wrapf(
		place.ErrCorrupt,
		"log %d is missing or holds no header that passes its checks, but the root "+
			"holds its head or a later log",
		lost,
	)
}

// lostLog returns the first generation from g on whose log is missing or has no header
// of database db that passes, though the root holds its head or a later log. It returns
// 0 when there is none. A log and its header are durable before its head or the next
// log exists, so a crash never leaves such a root. Only head 1 comes before the header
// of its log.
func (r *recovery) lostLog(g, db uint64) (uint64, error) {
	live := r.heads[len(r.heads)-1]
	if live == 1 {
		live = 0
	}
	if len(r.logs) > 0 {
		live = max(live, r.logs[len(r.logs)-1]-1)
	}
	b := make([]byte, log.FramesStart)
	for ; g <= live; g++ {
		if !slices.Contains(r.logs, g) {
			return g, nil
		}
		clear(b)
		if err := r.reread(g, b, 0); err != nil {
			return 0, err
		}
		_, _, ok, err := r.verifiedHeader(b, db, g)
		if err != nil {
			return 0, err
		}
		if !ok {
			return g, nil
		}
	}
	return 0, nil
}

// read reads the whole log file of generation into the buffer of r. It returns false
// when no such file exists.
func (r *recovery) read(generation uint64) ([]byte, bool, error) {
	return r.readInto(&r.buf, generation)
}

// readInto reads the whole log file of generation into buf.
func (r *recovery) readInto(
	buf *[]byte,
	generation uint64,
) (b []byte, ok bool, err error) {
	name := log.Name(generation)
	if ok, err = r.fs.Exists(name); err != nil || !ok {
		return nil, false, err
	}
	f, err := r.fs.Open(name, os.O_RDONLY)
	if err != nil {
		return nil, false, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	info, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	// A file that a live writer grows may give a new size at each call.
	size := int(info.Size())
	*buf = slices.Grow((*buf)[:0], size)[:size]
	if _, err = f.ReadAt(*buf, 0); err != nil && !errors.Is(err, io.EOF) {
		return nil, false, err
	}
	return *buf, true, nil
}

// reread reads n bytes at off of the log of generation again, into b.
func (r *recovery) reread(generation uint64, b []byte, off int64) error {
	f, err := r.fs.Open(log.Name(generation), os.O_RDONLY)
	if err != nil {
		return err
	}
	_, err = f.ReadAt(b, off)
	if errors.Is(err, io.EOF) {
		err = nil
	}
	return errors.Join(err, f.Close())
}

// header returns the header of the log of generation in b, from the first copy that
// passes, and the crc field of the copy at 0 that the first frame links to.
func (r *recovery) header(b []byte, db, generation uint64) (log.Header, uint32, bool) {
	if len(b) < log.FramesStart {
		return log.Header{}, 0, false
	}
	for _, off := range []uint64{0, log.HeaderCopy} {
		h, err := log.DecodeHeader(b[off:], db, generation, off)
		if err != nil {
			continue
		}
		return h, h.CRC(), true
	}
	return log.Header{}, 0, false
}

// verifiedHeader is header with the second read of the header copies of the rule that a
// failed check is read again before recovery decides.
func (r *recovery) verifiedHeader(
	b []byte,
	db, generation uint64,
) (log.Header, uint32, bool, error) {
	if h, crc, ok := r.header(b, db, generation); ok {
		return h, crc, true, nil
	}
	if len(b) < log.FramesStart {
		return log.Header{}, 0, false, nil
	}
	if err := r.reread(generation, b[:log.FramesStart], 0); err != nil {
		return log.Header{}, 0, false, err
	}
	h, crc, ok := r.header(b, db, generation)
	return h, crc, ok, nil
}

// frameAt returns the frame at off of the log of r.gen in b when it is valid: its
// magic, bounds, and check pass, and it continues sequence with a link to prev.
func (r *recovery) frameAt(b []byte, off int64, sequence uint64, prev uint32) (
	log.Frame,
	bool,
) {
	if off+log.FrameHeaderSize > int64(len(b)) {
		return log.Frame{}, false
	}
	f, err := log.DecodeFrame(b[off:], r.db, r.gen, uint64(off))
	return f, err == nil && f.Sequence == sequence && f.PrevCRC == prev
}

// rereadFrame reads the frame at off of the log of r.gen into b again: its header, and
// then the bytes that the header bounds, so the padding after a synced frame costs one
// small read.
func (r *recovery) rereadFrame(b []byte, off int64) error {
	head := off + log.FrameHeaderSize
	if head > int64(len(b)) {
		return nil
	}
	if err := r.reread(r.gen, b[off:head], off); err != nil {
		return err
	}
	size, ok := log.FrameSize(b[off:head])
	if !ok {
		return nil
	}
	return r.reread(r.gen, b[head:min(off+int64(size), int64(len(b)))], head)
}

// nextFrame returns the valid frame of the log of r.gen in b that continues sequence
// with a link to prev, and its offset. The frame starts at end or at the next block.
// When neither start holds one, nextFrame reads both again, in that order, before it
// decides.
func (r *recovery) nextFrame(b []byte, end int64, sequence uint64, prev uint32) (
	int64,
	log.Frame,
	bool,
	error,
) {
	starts := []int64{end, (end + log.BlockSize - 1) &^ (log.BlockSize - 1)}
	if starts[1] == end {
		starts = starts[:1]
	}
	// A valid frame at the next block rules out one at end, whose next frame would link
	// to it, so the second read waits until both starts fail.
	for _, off := range starts {
		if f, ok := r.frameAt(b, off, sequence, prev); ok {
			return off, f, true, nil
		}
	}
	for _, off := range starts {
		if err := r.rereadFrame(b, off); err != nil {
			return 0, log.Frame{}, false, err
		}
		if f, ok := r.frameAt(b, off, sequence, prev); ok {
			return off, f, true, nil
		}
	}
	return 0, log.Frame{}, false, nil
}

// headLog reads the log of the head, and returns its bytes, its header, and the crc
// that its first frame links to. It returns false for the log 1 of a new database whose
// headers a crash tore, which holds no entry.
func (r *recovery) headLog() ([]byte, log.Header, uint32, bool, error) {
	r.gen = r.head.Generation
	b, ok, err := r.read(r.gen)
	if err != nil {
		return nil, log.Header{}, 0, false, err
	}
	if !ok {
		return nil, log.Header{}, 0, false, errors.Wrapf(
			place.ErrCorrupt,
			"log %d of the head is missing",
			r.gen,
		)
	}
	r.size = int64(len(b))
	h, prev, ok, err := r.verifiedHeader(b, r.db, r.gen)
	if err != nil {
		return nil, log.Header{}, 0, false, err
	}
	if !ok {
		fresh, err := r.fresh1(b)
		if err != nil || fresh {
			return nil, log.Header{}, 0, false, err
		}
		return nil, log.Header{}, 0, false, errors.Wrapf(
			place.ErrCorrupt,
			"no header of log %d passes",
			r.gen,
		)
	}
	if err = checkSize(h, b); err != nil {
		return nil, log.Header{}, 0, false, err
	}
	r.first, r.logHeader = h.Sequence, h
	return b, h, prev, true, nil
}

// replay applies every entry of the logs after the head to replay, in log order, and
// leaves r at the end of the last valid frame. It refuses with an error that wraps
// place.ErrCorrupt when synced bytes are bad.
func (r *recovery) replay(
	apply func(sequence uint64, records []log.Record) error,
) error {
	b, h, prev, ok, err := r.headLog()
	if err != nil || !ok {
		return err
	}
	sequence, end := h.Sequence, int64(log.FramesStart)
	for {
		if end, sequence, prev, err = r.frames(
			b,
			end,
			sequence,
			prev,
			apply,
		); err != nil {
			return err
		}
		next, crc, ok, err := r.follow(end, sequence, prev)
		if err != nil {
			return err
		}
		if ok {
			r.buf, r.following = r.following, r.buf
			b, prev, end = next, crc, log.FramesStart
			continue
		}
		if err = r.scan(b, r.gen, end, sequence); err != nil {
			return err
		}
		r.pos = log.Position{End: end, Sequence: sequence, PrevCRC: prev}
		return nil
	}
}

// fresh1 reports whether the log in b is the log 1 of a new database whose headers a
// crash tore: it holds only zeros after them, since the headers are durable before the
// first frame, and no later head or log is there. Recovery then makes r start the log.
func (r *recovery) fresh1(b []byte) (bool, error) {
	if r.gen != 1 || max(newest(r.heads), newest(r.logs)) > 1 ||
		len(b) < log.FramesStart {
		return false, nil
	}
	if ok, err := r.zeros(b, 1, log.FramesStart); err != nil || !ok {
		return false, err
	}
	r.fresh, r.first = true, 1
	r.pos = log.Position{End: log.FramesStart, Sequence: 1}
	return true, nil
}

// checkSize refuses a log in b whose size differs from the size in its header h.
func checkSize(h log.Header, b []byte) error {
	if h.Size == uint64(len(b)) {
		return nil
	}
	return errors.Wrapf(
		place.ErrCorrupt,
		"log %d is %d bytes, not the %d bytes of its header",
		h.Generation,
		len(b),
		h.Size,
	)
}

// follow reports whether the next log goes on after the last valid frame of log r.gen,
// which ends at end, and then moves r to it and returns its bytes and the crc field of
// its first header. A next log that links to another frame, or whose headers fail
// though a frame was in it, refuses with an error that wraps place.ErrCorrupt.
func (r *recovery) follow(
	end int64,
	sequence uint64,
	prev uint32,
) ([]byte, uint32, bool, error) {
	next, ok, err := r.readInto(&r.following, r.gen+1)
	if err != nil || !ok {
		return nil, 0, false, err
	}
	h, crc, passes, err := r.verifiedHeader(next, r.db, r.gen+1)
	switch {
	case err != nil:
		return nil, 0, false, err
	case passes && h.PrevCRC == prev && h.Sequence == sequence:
		if err = checkSize(h, next); err != nil {
			return nil, 0, false, err
		}
		r.gen++
		r.first, r.logHeader, r.size = h.Sequence, h, int64(len(next))
		// The offset of last is in the log before, where its frame is durable.
		r.last = r.last[:0]
		return next, crc, true, nil
	case passes:
		return nil, 0, false, errors.Wrapf(
			place.ErrCorrupt,
			"log %d links to another frame than the end of log %d at %d",
			r.gen+1,
			r.gen,
			end,
		)
	}
	// Its headers are durable before its first frame, so only zeros after them show
	// that it never held one.
	prepared, err := r.zeros(next, r.gen+1, log.FramesStart)
	if err != nil || prepared {
		return nil, 0, false, err
	}
	if err = r.scan(next, r.gen+1, log.FramesStart, sequence); err != nil {
		return nil, 0, false, err
	}
	return nil, 0, false, errors.Wrapf(
		place.ErrCorrupt,
		"no header of log %d passes",
		r.gen+1,
	)
}

// frames applies the valid frames of the log of generation r.gen in b from end, and
// returns the end of the last one with the sequence and link that follow it.
func (r *recovery) frames(
	b []byte,
	end int64,
	sequence uint64,
	prev uint32,
	apply func(sequence uint64, records []log.Record) error,
) (int64, uint64, uint32, error) {
	for {
		off, f, ok, err := r.nextFrame(b, end, sequence, prev)
		if err != nil {
			return 0, 0, 0, err
		}
		if !ok {
			return end, sequence, prev, nil
		}
		if err = r.entries(f, apply); err != nil {
			return 0, 0, 0, err
		}
		end = off + int64(f.Size())
		r.last, r.lastOff = append(r.last[:0], b[off:end]...), off
		r.clean = f.Count == 0 && f.Clean
		sequence, prev = f.Sequence+uint64(f.Count), f.CRC
	}
}

// entries applies the entries of f that the head does not cover.
func (r *recovery) entries(
	f log.Frame,
	apply func(sequence uint64, records []log.Record) error,
) error {
	b := f.Entries
	for i := range uint64(f.Count) {
		n, err := r.dec.Reset(b)
		if err != nil {
			return err
		}
		var records []log.Record
		for {
			rec, ok, err := r.dec.Next()
			if err != nil {
				return err
			}
			if !ok {
				break
			}
			records = append(records, log.Clone(rec))
		}
		b = b[n:]
		if err = apply(f.Sequence+i, records); err != nil {
			return err
		}
	}
	return nil
}

// scan applies the torn tail rule to the log of generation in b from off: a frame that
// passes at its own offset there proves that synced bytes are bad. It reads the bytes
// twice.
func (r *recovery) scan(b []byte, generation uint64, off int64, sequence uint64) error {
	at, _, ok, err := r.findFrame(b, generation, off)
	if err != nil || !ok {
		return err
	}
	return errors.Wrapf(
		place.ErrCorrupt,
		"log %d holds a valid frame at %d after a bad frame before entry %d",
		generation,
		at,
		sequence,
	)
}

// rereadBlock is the size of the blocks of the second read of findFrame.
const rereadBlock = 4 << 20

// findFrame returns the first frame from off on of the log of generation in b that
// passes at its own offset, and its offset. When b holds none, it reads the file again
// in blocks of rereadBlock, since the first read can be wrong. It returns false when
// neither read holds one.
func (r *recovery) findFrame(
	b []byte,
	generation uint64,
	off int64,
) (at int64, f log.Frame, ok bool, err error) {
	size := int64(len(b))
	if off >= size {
		return 0, log.Frame{}, false, nil
	}
	if at, f, ok = r.frameIn(b[off:], off, off, generation); ok {
		return at, f, true, nil
	}
	file, err := r.fs.Open(log.Name(generation), os.O_RDONLY)
	if err != nil {
		return 0, log.Frame{}, false, err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	block := make([]byte, min(rereadBlock+log.FrameHeaderSize, size-off))
	for pos := off; pos < size; pos += rereadBlock {
		n := min(int64(len(block)), size-pos)
		if _, err = file.ReadAt(block[:n], pos); err != nil && !errors.Is(err, io.EOF) {
			return 0, log.Frame{}, false, err
		}
		end := min(pos+rereadBlock, size)
		if at, f, ok, err = r.frameAcross(file, block[:n], pos, max(pos, off), end,
			size, generation); err != nil || ok {
			return at, f, ok, err
		}
	}
	return 0, log.Frame{}, false, nil
}

// frameIn returns the first frame of the log of generation that starts at from or after
// it and passes at its own offset, from tail, the bytes of the log from base on.
func (r *recovery) frameIn(
	tail []byte,
	base, from int64,
	generation uint64,
) (int64, log.Frame, bool) {
	end := base + int64(len(tail))
	for at := log.NextMagic(tail, base, from); at >= 0 &&
		at+log.FrameHeaderSize <= end; at = log.NextMagic(tail, base, at+8) {
		c := tail[at-base:]
		if _, ok := log.FrameSize(c); !ok {
			continue
		}
		if f, err := log.DecodeFrame(c, r.db, generation, uint64(at)); err == nil {
			return at, f, true
		}
	}
	return 0, log.Frame{}, false
}

// frameAcross returns the first frame of the log of generation in file, of size bytes,
// that starts from from to below end and passes at its own offset. block holds the
// bytes of file from pos on. It reads each frame that a header in block names whole
// from file.
func (r *recovery) frameAcross(
	file xfs.File,
	block []byte,
	pos, from, end, size int64,
	generation uint64,
) (int64, log.Frame, bool, error) {
	for at := log.NextMagic(block, pos, from); at >= 0 && at < end &&
		at+log.FrameHeaderSize <= size; at = log.NextMagic(block, pos, at+8) {
		n, ok := log.FrameSize(block[at-pos:])
		if !ok || at+int64(n) > size {
			continue
		}
		c := make([]byte, n)
		if _, err := file.ReadAt(c, at); err != nil && !errors.Is(err, io.EOF) {
			return 0, log.Frame{}, false, err
		}
		if f, err := log.DecodeFrame(c, r.db, generation, uint64(at)); err == nil {
			return at, f, true, nil
		}
	}
	return 0, log.Frame{}, false, nil
}

// rewrite makes what recovery read and builds on durable again. It syncs the root, and
// writes again, with the same bytes, the last valid frame and both header copies of the
// newest log: a failed sync before the stop may have left them only in the page cache.
// It then syncs the head in use, and writes nothing to it, since a crash can zero a
// block that a write touches, and the head may have no older copy.
func (r *recovery) rewrite() error {
	// A removed next log can come back while its removal is not durable. Its header
	// links to the last valid frame, so recovery would refuse a live log that went on.
	if err := r.fs.SyncDir(""); err != nil {
		return err
	}
	// A fresh log 1 holds nothing yet.
	if !r.fresh {
		if err := r.rewriteLog(); err != nil {
			return err
		}
	}
	return checkpoint.Sync(r.fs, r.head.Generation)
}

func (r *recovery) rewriteLog() error {
	f, err := r.fs.Open(log.Name(r.gen), os.O_RDWR)
	if err != nil {
		return err
	}
	err = r.writeHeaders(f)
	if err == nil && len(r.last) > 0 && r.lastOff >= log.FramesStart {
		_, err = f.WriteAt(r.last, r.lastOff)
	}
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

// writeHeaders writes both header copies of the log of r.gen to f, and syncs the first
// before it writes the second, which it does not sync. A copy that fails its check on
// two reads goes first, so a power cut never tears the only copy that passes.
func (r *recovery) writeHeaders(f xfs.File) error {
	first, second := uint64(0), uint64(log.HeaderCopy)
	b := make([]byte, log.HeaderSize)
	passes := false
	for range 2 {
		if _, err := f.ReadAt(b, int64(second)); err != nil {
			return err
		}
		if _, err := log.DecodeHeader(b, r.db, r.gen, second); err == nil {
			passes = true
			break
		}
	}
	if !passes {
		first, second = second, first
	}
	if _, err := f.WriteAt(r.logHeader.Encode(first), int64(first)); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	_, err := f.WriteAt(r.logHeader.Encode(second), int64(second))
	return err
}

var errRestartSize = errors.New("restart frame does not fit")

func (r *recovery) frameStart() int64 {
	return (r.pos.End + log.BlockSize - 1) &^ (log.BlockSize - 1)
}

// A plain mark after a clean stop keeps the sequence and the live log. Otherwise the
// first frame holds all cuts and Restart, even after a retry in a new log.
func (r *recovery) restart(records []log.Record) error {
	frame := log.Frame{Sequence: r.pos.Sequence, PrevCRC: r.pos.PrevCRC}
	start := r.frameStart()
	if len(records) > 0 {
		var e log.Entry
		for _, rec := range records {
			e.Add(rec)
		}
		frame.Count, frame.Entries = 1, e.Bytes()
		var err error
		if start, err = r.fitRestart(&frame, start); err != nil {
			return err
		}
	}
	b := frame.Append(nil, r.db, r.gen, uint64(start))
	f, err := r.fs.Open(log.Name(r.gen), os.O_RDWR)
	if err != nil {
		return err
	}
	if _, err = f.WriteAt(b, start); err != nil {
		return errors.Join(err, f.Close())
	}
	if err = errors.Join(f.Sync(), f.Close()); err != nil {
		return errors.Join(log.ErrSyncFailed, err)
	}
	r.pos = log.Position{
		End:      start + int64(len(b)),
		Sequence: frame.Sequence + uint64(frame.Count),
		PrevCRC:  frame.CRC,
	}
	return nil
}

func (r *recovery) fitRestart(frame *log.Frame, start int64) (int64, error) {
	size := int64(frame.Size())
	limit := min(int64(log.MaxFrame), max(r.size-start, r.logSize-log.FramesStart))
	if size > limit {
		return 0, errors.Wrapf(
			errRestartSize,
			"Restart needs %d bytes, limit %d",
			size,
			limit,
		)
	}
	if r.switched || start+size <= r.size/4*3 || log.FramesStart+size > r.logSize {
		return start, nil
	}
	whole, err := r.nextWhole()
	if err != nil {
		return 0, err
	}
	if start+size > r.size && (!whole || r.preparing) {
		r.preparing = true
		if err = log.Prepare(r.fs, r.gen+1, r.logSize); err != nil {
			return 0, err
		}
		r.preparing, whole = false, true
	}
	if whole {
		if frame.PrevCRC, err = r.next(); err != nil {
			return 0, err
		}
		r.switched, start = true, log.FramesStart
		r.pos.End, r.pos.PrevCRC = start, frame.PrevCRC
	}
	return start, nil
}

// nextWhole reports whether the file of the next log exists at its full size.
func (r *recovery) nextWhole() (bool, error) {
	name := log.Name(r.gen + 1)
	ok, err := r.fs.Exists(name)
	if err != nil || !ok {
		return false, err
	}
	f, err := r.fs.Open(name, os.O_RDONLY)
	if err != nil {
		return false, err
	}
	info, err := f.Stat()
	if err = errors.Join(err, f.Close()); err != nil {
		return false, err
	}
	return info.Size() == r.logSize, nil
}

// next makes the whole next log live: it writes and syncs both header copies, and
// returns the crc field of the copy at 0. The entry of the file in the root must be
// durable.
func (r *recovery) next() (uint32, error) {
	gen := r.gen + 1
	h := log.Header{
		DB:         r.db,
		Generation: gen,
		Sequence:   r.pos.Sequence,
		Size:       uint64(r.logSize),
		PrevCRC:    r.pos.PrevCRC,
	}
	f, err := r.fs.Open(log.Name(gen), os.O_RDWR)
	if err != nil {
		return 0, err
	}
	if err = log.WriteHeader(f, h); err == nil {
		if err = f.Sync(); err != nil {
			err = errors.Join(log.ErrSyncFailed, err)
		}
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return 0, err
	}
	r.gen, r.first, r.logHeader, r.size = gen, h.Sequence, h, r.logSize
	return h.CRC(), nil
}
