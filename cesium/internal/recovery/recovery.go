// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package recovery rebuilds the state of a database from its heads and logs, also from
// damaged ones, and repairs a root that does not open.
package recovery

import (
	"bytes"
	"io"
	"math/rand/v2"
	"os"
	"slices"

	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/meta"
	"github.com/synnaxlabs/cesium/internal/names"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	xtime "github.com/synnaxlabs/x/time"
)

// RootConfig configures the files and the state of the root of a DB, for its open and
// for a repair of it.
type RootConfig struct {
	FS        xfs.FS
	MetaCodec encoding.Codec
	Clock     xtime.Clock
	Random    rand.Source
	Executor  func(f func())
	// Steps runs each step of the owners of the DB. It is nil without WithExecutor, so
	// that each owner runs its steps on its own goroutine.
	Steps func(f func())
	// Identity is the database identity that the caller holds, or 0 when it holds none.
	Identity uint64
	// IdentityStore has the caller store the identity that Open draws.
	IdentityStore func(id uint64) error
	// LogFileSize is the size of each new log file.
	LogFileSize int64
	// LogDeleteReserve is the delete reserve of each log file.
	LogDeleteReserve int64
	// FileSize is the size cap of a segment file.
	FileSize telem.Size
	// Threshold is state.Config.Threshold.
	Threshold float32
	// Version0Room returns the free space that a copy of an old data file may use. It
	// is nil without WithVersion0Rewritable.
	Version0Room func() telem.Size
}

// Recovery reads a root on the pointer log: the newest head that passes its checks,
// then every log entry after it, in log order.
type Recovery struct {
	FS xfs.FS
	// LogSize is the size of each new log file.
	LogSize int64
	// Heads and logs are the generations of the head and log files in the listing taken
	// at open.
	Heads, logs []uint64
	// DB is the identity of the database, and Head the header of the head in use.
	DB   uint64
	Head checkpoint.Header
	// Held is the database identity that the caller holds, or 0 when it holds none.
	Held uint64
	// readOnly is true for a repair, whose head pick removes no incomplete head.
	readOnly bool
	// Parts are the parts that Head names. A replay of a Tombstone or a Check reads
	// them.
	Parts *checkpoint.Index
	// headless is set for a repair of a root where no head passes.
	headless *headless
	// covered is the sequence of the last entry that the head of a repair covers. gaps
	// and lost hold the gaps and the lost logs of its last walk, in log order.
	covered uint64
	gaps    []gap
	lost    []lostLog
	// Gen is the generation of the newest log, Size the size of its file, and Fresh is
	// true when it holds no header yet. logHeader is its header.
	Gen       uint64
	Size      int64
	Fresh     bool
	logHeader log.Header
	// First is the sequence of the first entry of the newest log, and Pos is where it
	// goes on.
	First uint64
	Pos   log.Position
	// Clean is true when the last valid frame is a clean mark.
	Clean bool
	// preparing is true while the file of the next log can be cut short, and Switched
	// once the next log is live, so that a retry of Restart goes on from there.
	preparing, Switched bool
	// Last is the last valid frame of the newest log and its offset, which recovery
	// writes again. It is empty when that log holds no frame.
	Last    []byte
	lastOff int64
	// Buf holds the whole log that a repair walks, and Following the log after it.
	Buf, Following []byte
	Dec            log.Decoder
}

// List sorts the head and log files of the root, and reports whether a channel
// directory of the old layout exists.
func (r *Recovery) List() (old bool, err error) {
	infos, err := r.FS.List("")
	if err != nil {
		return false, err
	}
	for _, info := range infos {
		name := info.Name()
		if info.IsDir() {
			if _, ok := names.ParseDir(name); !ok {
				continue
			}
			if ok, err := r.FS.Exists(name + "/" + meta.File); err != nil {
				return false, err
			} else if ok {
				old = true
			}
			continue
		}
		if g, ok := names.ParseNumber(name, ".head"); ok {
			r.Heads = append(r.Heads, g)
		} else if g, ok := names.ParseNumber(name, ".log"); ok {
			r.logs = append(r.logs, g)
		}
	}
	slices.Sort(r.Heads)
	slices.Sort(r.logs)
	return old, nil
}

// newest returns the last of the sorted generations gs, or 0 when there is none.
func newest(gs []uint64) uint64 {
	if len(gs) == 0 {
		return 0
	}
	return gs[len(gs)-1]
}

// PickHead takes the newest head that passes without reading its parts, and removes
// each newer head that is not complete, unless r is read only. It returns nil when the
// root holds no head that passes and may start as a new database: at most an incomplete
// head 1, a log 1 that is missing or holds only zeros, and no part, segment, or check
// file. For any other root whose heads are all incomplete or corrupt, it returns an
// error that wraps place.ErrCorrupt. When the head names a database other than the one
// that r holds, it returns ErrIdentity before it changes any file, since an undo that a
// crash cut short can have renamed the parts.
func (r *Recovery) PickHead() (*state.Snapshot, error) {
	var incomplete []uint64
	for _, g := range slices.Backward(r.Heads) {
		h, s, err := checkpoint.Read(r.FS, g)
		switch {
		case errors.Is(err, checkpoint.ErrIncomplete):
			incomplete = append(incomplete, g)
			continue
		case errors.Is(err, place.ErrCorrupt):
			continue
		case err != nil:
			return nil, err
		}
		if h.DB != r.Held {
			return nil, identityError(h.DB, r.Held)
		}
		if r.readOnly {
			incomplete = nil
		}
		for _, gen := range incomplete {
			if err := xfs.Remove(r.FS, checkpoint.Name(gen)); err != nil {
				return nil, err
			}
		}
		if len(incomplete) > 0 {
			if err := r.FS.SyncDir(""); err != nil {
				return nil, err
			}
		}
		r.DB, r.Head = h.DB, h
		r.Parts = checkpoint.NewIndex(h, s)
		return s, nil
	}
	unused, err := r.unused(incomplete)
	if err != nil || unused {
		return nil, err
	}
	return nil, errors.Wrapf(
		place.ErrCorrupt,
		"no head of the database passes its checks: generations %v, with logs %v",
		r.Heads,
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
func (r *Recovery) unused(incomplete []uint64) (bool, error) {
	later := func(g uint64) bool { return g > 1 }
	if len(incomplete) < len(r.Heads) || slices.ContainsFunc(r.Heads, later) ||
		slices.ContainsFunc(r.logs, later) {
		return false, nil
	}
	v, ok, err := r.openLog(1, nil)
	if err != nil {
		return false, err
	}
	if ok {
		zeros, err := r.zerosIn(v, 0)
		if err = errors.Join(err, v.close()); err != nil || !zeros {
			return false, err
		}
	}
	name, err := r.DataFile()
	if err != nil {
		return false, err
	}
	if name != "" {
		return false, errors.Mark(errors.Wrapf(
			place.ErrCorrupt,
			"the root holds %s, and the heads and logs of its database are lost",
			name,
		), ErrHeadsLost)
	}
	return true, nil
}

// DataFile returns the name of a file that only a running database makes, or no name
// when the root holds none: a part, or a segment or check file of a channel directory.
func (r *Recovery) DataFile() (string, error) {
	infos, err := r.FS.List("")
	if err != nil {
		return "", err
	}
	for _, info := range infos {
		name := info.Name()
		if !info.IsDir() {
			if _, ok := names.ParseNumber(name, ".part"); ok {
				return name, nil
			}
			continue
		}
		if _, ok := names.ParseDir(name); !ok {
			continue
		}
		files, err := r.FS.List(name)
		if err != nil {
			return "", err
		}
		for _, file := range files {
			if names.IsSegmentOrCheck(file.Name()) {
				return name + "/" + file.Name(), nil
			}
		}
	}
	return "", nil
}

// zeros is zerosIn for a repair, which holds the whole log of generation in b.
func (r *Recovery) zeros(b []byte, generation uint64, off int64) (bool, error) {
	return r.zerosIn(r.whole(generation, b), off)
}

// zerosIn reports whether v holds only zeros from off on. One read can be wrong either
// way, so it reads them again until two reads agree.
func (r *Recovery) zerosIn(v *logBytes, off int64) (bool, error) {
	if off >= v.size {
		return true, nil
	}
	read := v
	for yes, no := 0, 0; ; {
		zeros, err := read.zerosFrom(off)
		if read != v {
			err = errors.Join(err, read.close())
		}
		if err != nil {
			return false, err
		}
		if zeros {
			yes++
		} else {
			no++
		}
		if yes == 2 || no == 2 {
			return yes == 2, nil
		}
		if read, err = v.again(); err != nil {
			return false, err
		}
	}
}

// newestHead returns the header of the newest head that passes its checks, and false
// when none passes. It passes over a head whose read gives an error of skip too.
func (r *Recovery) newestHead(skip ...error) (checkpoint.Header, bool, error) {
	skip = append(skip, checkpoint.ErrIncomplete, place.ErrCorrupt)
	for _, g := range slices.Backward(r.Heads) {
		h, _, err := checkpoint.Read(r.FS, g)
		if err == nil {
			return h, true, nil
		}
		if !errors.IsAny(err, skip...) {
			return checkpoint.Header{}, false, err
		}
	}
	return checkpoint.Header{}, false, nil
}

// LogEmpty reports whether the log of generation holds no frame, from the identity in
// its own header, since no head names one.
func (r *Recovery) LogEmpty(generation uint64) (empty bool, err error) {
	v, ok, err := r.openLog(generation, nil)
	if err != nil {
		return false, err
	}
	if !ok {
		return true, nil
	}
	defer func() { err = errors.Join(err, v.close()) }()
	b, err := v.bytes(0, log.FramesStart)
	if err != nil {
		return false, err
	}
	db, ok := log.HeaderDB(b)
	if !ok {
		return true, nil
	}
	if _, _, ok = r.header(b, db, generation); !ok {
		return true, nil
	}
	_, ok, err = v.frame(log.FramesStart, db)
	if err != nil {
		return false, err
	}
	return !ok, nil
}

// Identity returns the identity of the database whose heads and logs r lists, and the
// name of the file it read it from: the newest head that passes its checks, else the
// newest log whose header passes. A file of a format that only a newer version reads
// does not pass. It returns 0 and no name when none passes.
func (r *Recovery) Identity() (uint64, string, error) {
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

// CheckLogs returns an error that wraps place.ErrCorrupt when the log of the newest
// head that passes, or a log after it, is lost: recovery would stop before it, and lose
// each later entry with no error. It changes no file, so the next open refuses too.
func (r *Recovery) CheckLogs() error {
	if len(r.Heads) == 0 {
		return nil
	}
	// The log of the oldest head names the database too, so a root that lost no log
	// costs no read of a head.
	oldest, b := r.Heads[0], make([]byte, log.HeaderSize)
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
	// database, which PickHead would refuse.
	if h.DB != r.Held {
		return identityError(h.DB, r.Held)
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
func (r *Recovery) lostLog(g, db uint64) (uint64, error) {
	live := r.Heads[len(r.Heads)-1]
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

// logWindow is the size of the reads of a window of a log file. A window holds a few
// blocks and the largest frame that recovery reads, never the whole file.
const logWindow = 16 * log.BlockSize

// logBytes reads the log file of one generation by offset. It holds the bytes of the
// file from base on: all of them when a repair read the whole file, else a window that
// moves forward as recovery reads on. A second read writes into the bytes it holds, so
// that recovery decides on the last read.
type logBytes struct {
	fs   xfs.FS
	gen  uint64
	size int64
	// file is the open file of a window, and nil when buf holds the whole file.
	file xfs.File
	base int64
	buf  []byte
}

// openLog opens the log file of generation as a window, or reads it whole into buf when
// buf is not nil. It returns false when no such file exists.
func (r *Recovery) openLog(generation uint64, buf *[]byte) (*logBytes, bool, error) {
	if buf != nil {
		b, ok, err := r.readInto(buf, generation)
		if err != nil || !ok {
			return nil, false, err
		}
		return r.whole(generation, b), true, nil
	}
	name := log.Name(generation)
	if ok, err := r.FS.Exists(name); err != nil || !ok {
		return nil, false, err
	}
	f, err := r.FS.Open(name, os.O_RDONLY)
	if err != nil {
		return nil, false, err
	}
	info, err := f.Stat()
	if err != nil {
		return nil, false, errors.Join(err, f.Close())
	}
	return &logBytes{fs: r.FS, gen: generation, size: info.Size(), file: f}, true, nil
}

// whole returns the logBytes of b, the whole log file of generation.
func (r *Recovery) whole(generation uint64, b []byte) *logBytes {
	return &logBytes{fs: r.FS, gen: generation, size: int64(len(b)), buf: b}
}

// again opens the file of v as a new window of the same size, for a second read.
func (v *logBytes) again() (*logBytes, error) {
	f, err := v.fs.Open(log.Name(v.gen), os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	return &logBytes{fs: v.fs, gen: v.gen, size: v.size, file: f}, nil
}

func (v *logBytes) close() error {
	if v.file == nil {
		return nil
	}
	return v.file.Close()
}

// bytes returns the n bytes of v at off, or fewer at the end of the file. A window
// keeps the bytes that it holds from off on, and reads the rest from the file.
func (v *logBytes) bytes(off, n int64) ([]byte, error) {
	n = min(n, v.size-off)
	if n <= 0 {
		return nil, nil
	}
	end := v.base + int64(len(v.buf))
	if off >= v.base && off+n <= end {
		return v.buf[off-v.base : off-v.base+n], nil
	}
	keep := 0
	if off >= v.base && off < end {
		keep = copy(v.buf, v.buf[off-v.base:])
	}
	fill := int(min(max(n, logWindow), v.size-off))
	v.buf, v.base = slices.Grow(v.buf[:keep], fill-keep)[:fill], off
	read, err := v.file.ReadAt(v.buf[keep:], off+int64(keep))
	if err != nil && !errors.Is(err, io.EOF) {
		v.buf = v.buf[:0]
		return nil, err
	}
	clear(v.buf[keep+read:])
	return v.buf[:n], nil
}

// frame decodes the frame at off of v in database db. It returns false when the frame
// fails its magic, bounds, or check.
func (v *logBytes) frame(off int64, db uint64) (log.Frame, bool, error) {
	head, err := v.bytes(off, log.FrameHeaderSize)
	if err != nil || len(head) < log.FrameHeaderSize {
		return log.Frame{}, false, err
	}
	n := int64(log.FrameHeaderSize)
	if size, ok := log.FrameSize(head); ok {
		n = int64(size)
	}
	b, err := v.bytes(off, n)
	if err != nil {
		return log.Frame{}, false, err
	}
	f, err := log.DecodeFrame(b, db, v.gen, uint64(off))
	return f, err == nil, nil
}

// zerosFrom reports whether one read of v holds only zeros from off on. It reads every
// byte after a byte that is not zero too, so that the next read of them is a second
// read.
func (v *logBytes) zerosFrom(off int64) (bool, error) {
	zeros := true
	for off < v.size {
		b, err := v.bytes(off, logWindow)
		if err != nil {
			return false, err
		}
		// Count is much faster than a loop over the bytes.
		zeros = zeros && bytes.Count(b, []byte{0}) == len(b)
		off += int64(len(b))
	}
	return zeros, nil
}

// readInto reads the whole log file of generation into buf.
func (r *Recovery) readInto(
	buf *[]byte,
	generation uint64,
) (b []byte, ok bool, err error) {
	name := log.Name(generation)
	if ok, err = r.FS.Exists(name); err != nil || !ok {
		return nil, false, err
	}
	f, err := r.FS.Open(name, os.O_RDONLY)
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
func (r *Recovery) reread(generation uint64, b []byte, off int64) error {
	f, err := r.FS.Open(log.Name(generation), os.O_RDONLY)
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
func (r *Recovery) header(b []byte, db, generation uint64) (log.Header, uint32, bool) {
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
func (r *Recovery) verifiedHeader(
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

// frameAt returns the frame at off of v when it is valid: its magic, bounds, and check
// pass, and it continues sequence with a link to prev.
func (r *Recovery) frameAt(v *logBytes, off int64, sequence uint64, prev uint32) (
	log.Frame,
	bool,
	error,
) {
	f, ok, err := v.frame(off, r.DB)
	return f, ok && f.Sequence == sequence && f.PrevCRC == prev, err
}

// rereadFrame reads the frame at off of v again: its header, and then the bytes that
// the header bounds, so the padding after a synced frame costs one small read.
func (r *Recovery) rereadFrame(v *logBytes, off int64) error {
	if off+log.FrameHeaderSize > v.size {
		return nil
	}
	head, err := v.bytes(off, log.FrameHeaderSize)
	if err != nil {
		return err
	}
	if err = r.reread(v.gen, head, off); err != nil {
		return err
	}
	size, ok := log.FrameSize(head)
	if !ok {
		return nil
	}
	b, err := v.bytes(off, int64(size))
	if err != nil {
		return err
	}
	return r.reread(v.gen, b[log.FrameHeaderSize:], off+log.FrameHeaderSize)
}

// nextFrame returns the valid frame of v that continues sequence with a link to prev,
// and its offset. The frame starts at end or at the next block. When neither start
// holds one, nextFrame reads both again, in that order, before it decides.
func (r *Recovery) nextFrame(v *logBytes, end int64, sequence uint64, prev uint32) (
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
		if f, ok, err := r.frameAt(v, off, sequence, prev); err != nil || ok {
			return off, f, ok, err
		}
	}
	for _, off := range starts {
		if err := r.rereadFrame(v, off); err != nil {
			return 0, log.Frame{}, false, err
		}
		if f, ok, err := r.frameAt(v, off, sequence, prev); err != nil || ok {
			return off, f, ok, err
		}
	}
	return 0, log.Frame{}, false, nil
}

// headLog is openHead for a repair, which reads the whole log of the head into r.Buf.
func (r *Recovery) headLog() ([]byte, log.Header, uint32, bool, error) {
	v, h, prev, ok, err := r.openHead(&r.Buf)
	if err != nil || !ok {
		return nil, log.Header{}, 0, false, err
	}
	return v.buf, h, prev, true, nil
}

// openHead opens the log of the head as a window, or reads it whole into buf when buf
// is not nil, and returns it with its header and the crc that its first frame links
// to. It returns false for the log 1 of a new database whose headers a crash tore,
// which holds no entry.
func (r *Recovery) openHead(buf *[]byte) (*logBytes, log.Header, uint32, bool, error) {
	r.Gen = r.Head.Generation
	v, ok, err := r.openLog(r.Gen, buf)
	if err != nil {
		return nil, log.Header{}, 0, false, err
	}
	if !ok {
		return nil, log.Header{}, 0, false, errors.Wrapf(
			place.ErrCorrupt,
			"log %d of the head is missing",
			r.Gen,
		)
	}
	h, prev, ok, err := r.headOf(v)
	if err != nil || !ok {
		return nil, log.Header{}, 0, false, errors.Join(err, v.close())
	}
	return v, h, prev, true, nil
}

// headOf checks the header of v, the log of the head.
func (r *Recovery) headOf(v *logBytes) (log.Header, uint32, bool, error) {
	r.Size = v.size
	b, err := v.bytes(0, log.FramesStart)
	if err != nil {
		return log.Header{}, 0, false, err
	}
	h, prev, ok, err := r.verifiedHeader(b, r.DB, r.Gen)
	if err != nil {
		return log.Header{}, 0, false, err
	}
	if !ok {
		fresh, err := r.fresh1(v)
		if err != nil || fresh {
			return log.Header{}, 0, false, err
		}
		return log.Header{}, 0, false, errors.Wrapf(
			place.ErrCorrupt,
			"no header of log %d passes",
			r.Gen,
		)
	}
	if err = checkLength(h, v.size); err != nil {
		return log.Header{}, 0, false, err
	}
	r.First, r.logHeader = h.Sequence, h
	return h, prev, true, nil
}

// Replay applies every entry of the logs after the head to replay, in log order, and
// leaves r at the end of the last valid frame. It refuses with an error that wraps
// place.ErrCorrupt when synced bytes are bad.
func (r *Recovery) Replay(
	apply func(sequence uint64, records []log.Record) error,
) (err error) {
	v, h, prev, ok, err := r.openHead(nil)
	if err != nil || !ok {
		return err
	}
	defer func() { err = errors.Join(err, v.close()) }()
	var (
		next     *logBytes
		sequence = h.Sequence
		end      = int64(log.FramesStart)
	)
	for {
		if end, sequence, prev, err = r.framesIn(
			v,
			end,
			sequence,
			prev,
			apply,
		); err != nil {
			return err
		}
		var crc uint32
		if next, crc, ok, err = r.openNext(end, sequence, prev, nil); err != nil {
			return err
		}
		if ok {
			err = v.close()
			v, prev, end = next, crc, log.FramesStart
			if err != nil {
				return err
			}
			continue
		}
		if err = r.scan(v, end, sequence); err != nil {
			return err
		}
		r.Pos = log.Position{End: end, Sequence: sequence, PrevCRC: prev}
		return nil
	}
}

// fresh1 reports whether v is the log 1 of a new database whose headers a crash tore:
// it holds only zeros after them, since the headers are durable before the first frame,
// and no later head or log is there. Recovery then makes r start the log.
func (r *Recovery) fresh1(v *logBytes) (bool, error) {
	if r.Gen != 1 || max(newest(r.Heads), newest(r.logs)) > 1 ||
		v.size < log.FramesStart {
		return false, nil
	}
	if ok, err := r.zerosIn(v, log.FramesStart); err != nil || !ok {
		return false, err
	}
	r.Fresh, r.First = true, 1
	r.Pos = log.Position{End: log.FramesStart, Sequence: 1}
	return true, nil
}

// checkSize refuses a log in b whose size differs from the size in its header h.
func checkSize(h log.Header, b []byte) error { return checkLength(h, int64(len(b))) }

// checkLength refuses a log of size bytes whose size differs from the size in its
// header h.
func checkLength(h log.Header, size int64) error {
	if h.Size == uint64(size) {
		return nil
	}
	return errors.Wrapf(
		place.ErrCorrupt,
		"log %d is %d bytes, not the %d bytes of its header",
		h.Generation,
		size,
		h.Size,
	)
}

// follow is openNext for a repair, which reads the next log whole into r.Following.
func (r *Recovery) follow(
	end int64,
	sequence uint64,
	prev uint32,
) ([]byte, uint32, bool, error) {
	next, crc, ok, err := r.openNext(end, sequence, prev, &r.Following)
	if err != nil || !ok {
		return nil, 0, false, err
	}
	return next.buf, crc, true, nil
}

// openNext reports whether the next log goes on after the last valid frame of log
// r.Gen, which ends at end, and then moves r to it and returns it, as a window or read
// whole into buf when buf is not nil, with the crc field of its first header. A next
// log that links to another frame, or whose headers fail though a frame was in it,
// refuses with an error that wraps place.ErrCorrupt.
func (r *Recovery) openNext(
	end int64,
	sequence uint64,
	prev uint32,
	buf *[]byte,
) (*logBytes, uint32, bool, error) {
	next, ok, err := r.openLog(r.Gen+1, buf)
	if err != nil || !ok {
		return nil, 0, false, err
	}
	crc, ok, err := r.goesOn(next, end, sequence, prev)
	if err != nil || !ok {
		return nil, 0, false, errors.Join(err, next.close())
	}
	return next, crc, true, nil
}

// goesOn is openNext once the next log is open as next.
func (r *Recovery) goesOn(
	next *logBytes,
	end int64,
	sequence uint64,
	prev uint32,
) (uint32, bool, error) {
	b, err := next.bytes(0, log.FramesStart)
	if err != nil {
		return 0, false, err
	}
	h, crc, passes, err := r.verifiedHeader(b, r.DB, next.gen)
	switch {
	case err != nil:
		return 0, false, err
	case passes && h.PrevCRC == prev && h.Sequence == sequence:
		if err = checkLength(h, next.size); err != nil {
			return 0, false, err
		}
		r.Gen++
		r.First, r.logHeader, r.Size = h.Sequence, h, next.size
		// The offset of last is in the log before, where its frame is durable.
		r.Last = r.Last[:0]
		return crc, true, nil
	case passes:
		return 0, false, errors.Wrapf(
			place.ErrCorrupt,
			"log %d links to another frame than the end of log %d at %d",
			next.gen,
			r.Gen,
			end,
		)
	}
	// Its headers are durable before its first frame, so only zeros after them show
	// that it never held one.
	prepared, err := r.zerosIn(next, log.FramesStart)
	if err != nil || prepared {
		return 0, false, err
	}
	if err = r.scan(next, log.FramesStart, sequence); err != nil {
		return 0, false, err
	}
	return 0, false, errors.Wrapf(
		place.ErrCorrupt,
		"no header of log %d passes",
		next.gen,
	)
}

// frames is framesIn for a repair, which holds the whole log of r.Gen in b.
func (r *Recovery) frames(
	b []byte,
	end int64,
	sequence uint64,
	prev uint32,
	apply func(sequence uint64, records []log.Record) error,
) (int64, uint64, uint32, error) {
	return r.framesIn(r.whole(r.Gen, b), end, sequence, prev, apply)
}

// framesIn applies the valid frames of v, the log of generation r.Gen, from end, and
// returns the end of the last one with the sequence and link that follow it.
func (r *Recovery) framesIn(
	v *logBytes,
	end int64,
	sequence uint64,
	prev uint32,
	apply func(sequence uint64, records []log.Record) error,
) (int64, uint64, uint32, error) {
	for {
		off, f, ok, err := r.nextFrame(v, end, sequence, prev)
		if err != nil {
			return 0, 0, 0, err
		}
		if !ok {
			return end, sequence, prev, nil
		}
		if err = r.entries(f, apply); err != nil {
			return 0, 0, 0, err
		}
		b, err := v.bytes(off, int64(f.Size()))
		if err != nil {
			return 0, 0, 0, err
		}
		end = off + int64(f.Size())
		r.Last, r.lastOff = append(r.Last[:0], b...), off
		r.Clean = f.Count == 0 && f.Clean
		sequence, prev = f.Sequence+uint64(f.Count), f.CRC
	}
}

// entries applies the entries of f that the head does not cover.
func (r *Recovery) entries(
	f log.Frame,
	apply func(sequence uint64, records []log.Record) error,
) error {
	b := f.Entries
	for i := range uint64(f.Count) {
		n, err := r.Dec.Reset(b)
		if err != nil {
			return err
		}
		var records []log.Record
		for {
			rec, ok, err := r.Dec.Next()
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

// scan applies the torn tail rule to v from off: a frame that passes at its own offset
// there proves that synced bytes are bad. It reads the bytes twice.
func (r *Recovery) scan(v *logBytes, off int64, sequence uint64) error {
	at, _, ok, err := r.findIn(v, off)
	if err != nil || !ok {
		return err
	}
	return errors.Wrapf(
		place.ErrCorrupt,
		"log %d holds a valid frame at %d after a bad frame before entry %d",
		v.gen,
		at,
		sequence,
	)
}

// findFrame is findIn for a repair, which holds the whole log of generation in b.
func (r *Recovery) findFrame(
	b []byte,
	generation uint64,
	off int64,
) (int64, log.Frame, bool, error) {
	return r.findIn(r.whole(generation, b), off)
}

// findIn returns the first frame of v from off on that passes at its own offset, and
// its offset. When v holds none, it reads the file again, since the first read can be
// wrong. It returns false when neither read holds one.
func (r *Recovery) findIn(v *logBytes, off int64) (int64, log.Frame, bool, error) {
	if off >= v.size {
		return 0, log.Frame{}, false, nil
	}
	if at, f, ok, err := r.frameFrom(v, off); err != nil || ok {
		return at, f, ok, err
	}
	again, err := v.again()
	if err != nil {
		return 0, log.Frame{}, false, err
	}
	at, f, ok, err := r.frameFrom(again, off)
	if err = errors.Join(err, again.close()); err != nil {
		return 0, log.Frame{}, false, err
	}
	return at, f, ok, nil
}

// frameFrom returns the first frame of v that starts at from or after it, on the 8-byte
// grid, and passes at its own offset.
func (r *Recovery) frameFrom(v *logBytes, from int64) (int64, log.Frame, bool, error) {
	for at := from; ; {
		b, err := v.bytes(at, logWindow)
		if err != nil {
			return 0, log.Frame{}, false, err
		}
		end := at + int64(len(b))
		magic := log.NextMagic(b, at, at)
		switch {
		case magic < 0 && end >= v.size, magic >= 0 &&
			magic+log.FrameHeaderSize > v.size:
			return 0, log.Frame{}, false, nil
		case magic < 0:
			// A magic that the end of b cuts starts at this offset.
			at = end &^ 7
			continue
		case magic+log.FrameHeaderSize > end:
			at = magic
			continue
		}
		f, ok, err := v.frame(magic, r.DB)
		if err != nil || ok {
			return magic, f, ok, err
		}
		at = magic + 8
	}
}

// Rewrite makes what recovery read and builds on durable again. It syncs the root, and
// writes again, with the same bytes, the last valid frame and both header copies of the
// newest log: a failed sync before the stop may have left them only in the page cache.
// It then syncs the head in use, and writes nothing to it, since a crash can zero a
// block that a write touches, and the head may have no older copy.
func (r *Recovery) Rewrite() error {
	// A removed next log can come back while its removal is not durable. Its header
	// links to the last valid frame, so recovery would refuse a live log that went on.
	if err := r.FS.SyncDir(""); err != nil {
		return err
	}
	// A fresh log 1 holds nothing yet.
	if !r.Fresh {
		if err := r.rewriteLog(); err != nil {
			return err
		}
	}
	return checkpoint.Sync(r.FS, r.Head.Generation)
}

func (r *Recovery) rewriteLog() error {
	f, err := r.FS.Open(log.Name(r.Gen), os.O_RDWR)
	if err != nil {
		return err
	}
	err = r.writeHeaders(f)
	if err == nil && len(r.Last) > 0 && r.lastOff >= log.FramesStart {
		_, err = f.WriteAt(r.Last, r.lastOff)
	}
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

// writeHeaders writes both header copies of the log of r.Gen to f, and syncs the first
// before it writes the second, which it does not sync. A copy that fails its check on
// two reads goes first, so a power cut never tears the only copy that passes.
func (r *Recovery) writeHeaders(f xfs.File) error {
	first, second := uint64(0), uint64(log.HeaderCopy)
	b := make([]byte, log.HeaderSize)
	passes := false
	for range 2 {
		if _, err := f.ReadAt(b, int64(second)); err != nil {
			return err
		}
		if _, err := log.DecodeHeader(b, r.DB, r.Gen, second); err == nil {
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

// ErrRestartSize is the error of a restart whose first frame no log file can hold.
var ErrRestartSize = errors.New("restart frame does not fit")

// FrameStart returns the offset of the first whole block after the last valid frame.
func (r *Recovery) FrameStart() int64 {
	return (r.Pos.End + log.BlockSize - 1) &^ (log.BlockSize - 1)
}

// Restart writes and syncs the first frame after an open. A plain mark after a clean
// stop keeps the sequence and the live log. Otherwise the first frame holds all cuts
// and Restart, even after a retry in a new log.
func (r *Recovery) Restart(records []log.Record) error {
	frame := log.Frame{Sequence: r.Pos.Sequence, PrevCRC: r.Pos.PrevCRC}
	start := r.FrameStart()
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
	b := frame.Append(nil, r.DB, r.Gen, uint64(start))
	f, err := r.FS.Open(log.Name(r.Gen), os.O_RDWR)
	if err != nil {
		return err
	}
	if _, err = f.WriteAt(b, start); err != nil {
		return errors.Join(err, f.Close())
	}
	if err = errors.Join(f.Sync(), f.Close()); err != nil {
		return errors.Join(log.ErrSyncFailed, err)
	}
	r.Pos = log.Position{
		End:      start + int64(len(b)),
		Sequence: frame.Sequence + uint64(frame.Count),
		PrevCRC:  frame.CRC,
	}
	return nil
}

func (r *Recovery) fitRestart(frame *log.Frame, start int64) (int64, error) {
	size := int64(frame.Size())
	limit := min(int64(log.MaxFrame), max(r.Size-start, r.LogSize-log.FramesStart))
	if size > limit {
		return 0, errors.Wrapf(
			ErrRestartSize,
			"Restart needs %d bytes, limit %d",
			size,
			limit,
		)
	}
	if r.Switched || start+size <= r.Size/4*3 || log.FramesStart+size > r.LogSize {
		return start, nil
	}
	whole, err := r.nextWhole()
	if err != nil {
		return 0, err
	}
	if start+size > r.Size && (!whole || r.preparing) {
		r.preparing = true
		if err = log.Prepare(r.FS, r.Gen+1, r.LogSize); err != nil {
			return 0, err
		}
		r.preparing, whole = false, true
	}
	if whole {
		if frame.PrevCRC, err = r.next(); err != nil {
			return 0, err
		}
		r.Switched, start = true, log.FramesStart
		r.Pos.End, r.Pos.PrevCRC = start, frame.PrevCRC
	}
	return start, nil
}

// nextWhole reports whether the file of the next log exists at its full size.
func (r *Recovery) nextWhole() (bool, error) {
	name := log.Name(r.Gen + 1)
	ok, err := r.FS.Exists(name)
	if err != nil || !ok {
		return false, err
	}
	f, err := r.FS.Open(name, os.O_RDONLY)
	if err != nil {
		return false, err
	}
	info, err := f.Stat()
	if err = errors.Join(err, f.Close()); err != nil {
		return false, err
	}
	return info.Size() == r.LogSize, nil
}

// next makes the whole next log live: it writes and syncs both header copies, and
// returns the crc field of the copy at 0. The entry of the file in the root must be
// durable.
func (r *Recovery) next() (uint32, error) {
	gen := r.Gen + 1
	h := log.Header{
		DB:         r.DB,
		Generation: gen,
		Sequence:   r.Pos.Sequence,
		Size:       uint64(r.LogSize),
		PrevCRC:    r.Pos.PrevCRC,
	}
	f, err := r.FS.Open(log.Name(gen), os.O_RDWR)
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
	r.Gen, r.First, r.logHeader, r.Size = gen, h.Sequence, h, r.LogSize
	return h.CRC(), nil
}

// StateConfig returns the config of the state of the root of cfg, without the hooks of
// its owner.
func StateConfig(cfg *RootConfig) state.Config {
	return state.Config{
		Versions: set.New[uint16](
			0, segment.RawVersion, segment.ProgressionVersion, segment.KeyframeVersion,
		),
		Version:    segment.VersionOf,
		Threshold:  cfg.Threshold,
		Block:      segment.BlockSize,
		EntryLimit: log.EntryLimitAt(cfg.LogDeleteReserve),
		Executor:   cfg.Steps,
		Bounds:     state.Bounds{Length: int64(cfg.FileSize)},
		Now:        func() telem.TimeStamp { return telem.NewTimeStamp(cfg.Clock.Now()) },

		Version0Rewritable: cfg.Version0Room != nil,
	}
}

// Create removes the head and log files that a cut-short create left in the root of r,
// and draws the identity of a new database.
func (r *Recovery) Create(cfg *RootConfig) error {
	for _, g := range r.Heads {
		if err := xfs.Remove(cfg.FS, checkpoint.Name(g)); err != nil {
			return err
		}
	}
	for _, g := range r.logs {
		if err := xfs.Remove(cfg.FS, log.Name(g)); err != nil {
			return err
		}
	}
	if err := cfg.FS.SyncDir(""); err != nil {
		return err
	}
	db := cfg.Random.Uint64()
	for db == 0 {
		db = cfg.Random.Uint64()
	}
	r.DB, r.Head = db, checkpoint.Header{DB: db, Generation: 1}
	r.Parts = &checkpoint.Index{}
	return nil
}

// Commit has the caller store the identity that Create drew, then writes snapshot, the
// state of the new database, as head 1 over the file of log 1, whose header the log
// writes at its start.
func (r *Recovery) Commit(cfg *RootConfig, snapshot *state.Snapshot) error {
	if err := log.Prepare(cfg.FS, 1, cfg.LogFileSize); err != nil {
		return err
	}
	if err := cfg.IdentityStore(r.DB); err != nil {
		return err
	}
	if err := checkpoint.Write(cfg.FS, r.DB, 1, snapshot); err != nil {
		return err
	}
	r.Heads, r.logs = []uint64{1}, []uint64{1}
	return nil
}
