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
	"encoding/binary"
	"fmt"
	"os"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

const indexFile = "index" + extension

// errUncovered is returned by a partial write that queued behind a write that failed.
var errUncovered = errors.New("an earlier write of the index failed")

type indexPersist struct {
	p   *pointerPersist
	idx *index
	Config
}

func openIndexPersist(idx *index, cfg Config) (*indexPersist, error) {
	p, err := openPointerPersist(cfg.FS)
	if err != nil {
		return nil, err
	}
	p.errorHandler = cfg.ErrorHandler
	return &indexPersist{p: p, idx: idx}, nil
}

func (ip *indexPersist) load() ([]pointer, error) {
	return ip.p.load()
}

// wholePointers returns, in order, the pointers of ptrs that a write of the index left
// whole, and apart from them the pointers with a lost bound. It skips a pointer that
// names the same data as the whole pointer before it, starts before that pointer ends,
// or ends before it starts: a torn write in place that shifts the pointers leaves such
// pointers among whole ones. It stops at a pointer that holds no bytes, as a crash
// between the truncate and the write of an append leaves at the end. It reuses the
// memory of ptrs.
func wholePointers(ptrs []pointer) (whole, unplaced []pointer) {
	whole = ptrs[:0]
	for _, p := range ptrs {
		if p.lostBound() {
			unplaced = append(unplaced, p)
			continue
		}
		if len(whole) > 0 {
			last := whole[len(whole)-1]
			sameData := p.fileKey == last.fileKey && p.offset == last.offset &&
				p.size == last.size
			if sameData || p.Start < last.End {
				continue
			}
		}
		if p.size == 0 {
			break
		}
		if p.End < p.Start {
			continue
		}
		whole = append(whole, p)
	}
	return whole, unplaced
}

// prepare encodes the pointers from start or from the first unpersisted pointer, if
// earlier, so the returned write can run after the pointers change. A write that cannot
// run in place encodes every entry and replaces the whole file when it runs. Prepared
// writes run in the order they prepare, so the caller must hold idx.mu for writing and
// must run the returned write.
func (ip *indexPersist) prepare(start int) preparedWrite {
	ticket := ip.p.tickets.Add(1) - 1
	start = min(start, ip.idx.persistHead)
	// A failed write can leave any range of the file stale.
	stale := ip.p.uncovered(ip.p.rewritten)
	if stale {
		start = 0
	}
	// A write in place starts after the unplaced entries, which it leaves as they are.
	entries := ip.idx.mu.pointers[start:]
	start += len(ip.idx.mu.unplaced)
	full := !ip.p.inPlace(start, entries) || (stale && start > 0)
	var (
		files    []uint16
		unplaced []pointer
	)
	if full {
		start, entries = 0, ip.idx.unprotectedEntries()
		files, unplaced = dataFiles(ip.idx.mu.pointers), ip.idx.mu.unplaced
	}
	if start == 0 {
		ip.p.rewritten = ticket + 1
	}
	ip.p.hold(start, entries)
	ip.idx.persistHead = len(ip.idx.mu.pointers)
	buf, ok := ip.p.buffers.Get().(*[]byte)
	if !ok {
		buf = new([]byte)
	}
	*buf = ip.p.encode(*buf, entries)
	return preparedWrite{
		p:         ip.p,
		buf:       buf,
		start:     start,
		count:     ip.p.held,
		full:      full,
		files:     files,
		unplaced:  unplaced,
		ticket:    ticket,
		rewritten: ip.p.rewritten,
	}
}

// preparedWrite is one encoded write of the index. It owns its buffer until run.
type preparedWrite struct {
	p   *pointerPersist
	buf *[]byte
	// start is the position in the file of the first entry of buf.
	start int
	// count is the number of entries that the file holds after the write.
	count int
	// full is true when the write replaces the whole file.
	full bool
	// files holds the key of each data file that a pointer of a full write names. It
	// leaves out those of the unplaced entries, which no write adds to.
	files []uint16
	// unplaced holds the unplaced entries of a full write.
	unplaced []pointer
	ticket   uint64
	// rewritten is pointerPersist.rewritten when the write prepared.
	rewritten uint64
}

func (w preparedWrite) run() (err error) {
	defer w.p.buffers.Put(w.buf)
	w.p.Lock()
	defer w.p.Unlock()
	defer func() {
		if err != nil {
			w.p.failed.Store(w.ticket + 1)
		}
	}()
	for w.p.nextTicket != w.ticket {
		w.p.ticketDone.Wait()
	}
	defer func() {
		w.p.nextTicket++
		w.p.ticketDone.Broadcast()
	}()
	// A write failed after the last full rewrite this one follows, so a partial write
	// cannot restore the pointers that write left out. The next prepare rewrites them.
	if w.start > 0 && w.p.uncovered(w.rewritten) {
		return errUncovered
	}
	if w.full {
		return w.p.replace(*w.buf, w.files, w.unplaced)
	}
	if err := w.p.open(); err != nil {
		return err
	}
	if err := w.p.Truncate(int64(w.count) * pointerByteSize); err != nil {
		return err
	}
	_, err = w.p.WriteAt(*w.buf, int64(w.start*pointerByteSize))
	return err
}

func (ip *indexPersist) Close() error {
	return ip.p.Close()
}

type pointerPersist struct {
	pointerCodec
	fs.File
	sync.Mutex
	// buffers holds *[]byte. Overlapping prepares each need their own buffer.
	buffers sync.Pool
	// tickets counts prepared writes. A run waits for nextTicket to reach its ticket,
	// so a stale snapshot cannot truncate a newer one.
	tickets    atomic.Uint64
	ticketDone sync.Cond
	nextTicket uint64
	// failed is one more than the ticket of the last write that failed, or zero.
	failed atomic.Uint64
	// rewritten is one more than the ticket of the last write that prepared every
	// pointer, or zero. Guarded by idx.mu.
	rewritten uint64
	// held is the number of entries that the file holds after the last prepared write,
	// or after load before any, and heldLast is the start of the last of them, or
	// telem.TimeStampMax when that one is unplaced. Guarded by idx.mu.
	held     int
	heldLast telem.TimeStamp
	fs       fs.FS
	// missing holds the key of each data file that did not exist at the last replace.
	// Guarded by Mutex.
	missing      []uint16
	errorHandler func(error)
}

// inPlace reports whether a write of entries from position start of the file can run in
// place: it appends to the entries the file holds, or changes only the end and size of
// the last of them. A torn write in place then cannot give one pointer the range of
// another.
func (p *pointerPersist) inPlace(start int, entries []pointer) bool {
	if start >= p.held {
		return true
	}
	return start == p.held-1 && len(entries) > 0 && entries[0].Start == p.heldLast
}

func (p *pointerPersist) syncData(key uint16) error {
	f, err := p.fs.Open(fileKeyToName(key), os.O_WRONLY)
	if err != nil {
		return err
	}
	return errors.Combine(f.Sync(), f.Close())
}

// scannedFiles is the count of data files past which dataFiles finds them in a set. A
// scan of a few keys costs less than a hash.
const scannedFiles = 64

// dataFiles returns the key of each data file that a pointer of ptrs names, once.
func dataFiles(ptrs []pointer) []uint16 {
	var (
		keys []uint16
		seen set.Set[uint16]
	)
	for _, ptr := range ptrs {
		if len(keys) > 0 && keys[len(keys)-1] == ptr.fileKey {
			continue
		}
		var known bool
		if seen == nil {
			known = slices.Contains(keys, ptr.fileKey)
		} else {
			known = seen.Contains(ptr.fileKey)
		}
		if known {
			continue
		}
		keys = append(keys, ptr.fileKey)
		if seen != nil {
			seen.Add(ptr.fileKey)
		} else if len(keys) > scannedFiles {
			seen = set.New(keys...)
		}
	}
	return keys
}

// hold notes that the file ends with entries, from position start on, once the prepared
// write runs.
func (p *pointerPersist) hold(start int, entries []pointer) {
	p.held = start + len(entries)
	if len(entries) == 0 {
		return
	}
	last := entries[len(entries)-1]
	p.heldLast = last.Start
	// No domain starts there, so no write in place replaces the entry.
	if last.unplaced() {
		p.heldLast = telem.TimeStampMax
	}
}

// replace syncs each data file of files, then writes b as the whole index file through
// a synced temporary file and a rename, and opens the new file in place of the old. The
// data syncs come first, since the rename makes every pointer of b durable. A data file
// that does not exist has nothing to sync, and must not stop the writes of the channel.
// replace holds no handle from the close of the old file until the open of the new one
// succeeds.
func (p *pointerPersist) replace(b []byte, files []uint16, unplaced []pointer) error {
	var missing []uint16
	for _, key := range files {
		err := p.syncData(key)
		if errors.Is(err, os.ErrNotExist) {
			missing = append(missing, key)
			continue
		}
		if err != nil {
			return err
		}
	}
	if len(missing) > 0 && !slices.Equal(missing, p.missing) {
		p.errorHandler(missingError(p.decode(b), unplaced, missing))
	}
	p.missing = missing
	if err := p.Close(); err != nil {
		return err
	}
	if err := fs.WriteFile(p.fs, indexFile, b); err != nil {
		return err
	}
	return p.open()
}

// missingError returns the report of the data files that do not exist, with the time
// ranges that each holds. A range goes over the gaps between the domains of the file,
// and stops at an entry of another file or of unplaced, whose samples it must not name.
// ptrs are the entries of the index file.
func missingError(ptrs, unplaced []pointer, missing []uint16) error {
	const maxRanges = 8
	var errs error
	for _, key := range missing {
		var (
			ranges []telem.TimeRange
			joins  bool
		)
		for _, ptr := range ptrs {
			switch {
			case ptr.fileKey != key || slices.Contains(unplaced, ptr):
				joins = false
			case joins:
				ranges[len(ranges)-1].End = ptr.End
			default:
				ranges, joins = append(ranges, ptr.TimeRange), true
			}
		}
		more := ""
		if n := len(ranges) - maxRanges; n > 0 {
			ranges, more = ranges[:maxRanges], fmt.Sprintf(" and %d more", n)
		}
		errs = errors.Join(errs, errors.Newf(
			"data file %s does not exist, with the samples of %v%s",
			fileKeyToName(key),
			ranges,
			more,
		))
	}
	return errors.Mark(errs, ErrFileMissing)
}

// open opens the index file when a replace left no handle.
func (p *pointerPersist) open() error {
	if p.File != nil {
		return nil
	}
	f, err := p.fs.Open(indexFile, os.O_RDWR)
	if err != nil {
		return err
	}
	p.File = f
	return nil
}

// Close closes the index file and holds no handle after, also when it fails. It
// returns nil when it holds no handle.
func (p *pointerPersist) Close() error {
	if p.File == nil {
		return nil
	}
	f := p.File
	p.File = nil
	return f.Close()
}

// uncovered returns whether a write failed at or after the full rewrite that
// rewritten names, so the file can hold stale pointers that rewrite does not replace.
func (p *pointerPersist) uncovered(rewritten uint64) bool {
	failed := p.failed.Load()
	return failed > 0 && failed >= rewritten
}

func openPointerPersist(fsys fs.FS) (*pointerPersist, error) {
	f, err := fsys.Open(indexFile, os.O_CREATE|os.O_RDWR)
	if err != nil {
		return nil, err
	}
	p := &pointerPersist{File: f, fs: fsys}
	p.ticketDone.L = &p.Mutex
	return p, nil
}

func (p *pointerPersist) load() ([]pointer, error) {
	info, err := p.Stat()
	if err != nil {
		return nil, err
	}
	size := info.Size()

	b := make([]byte, size)
	if len(b) != 0 {
		if _, err = p.ReadAt(b, 0); err != nil {
			return nil, err
		}
	}
	pointers := p.decode(b)
	p.hold(0, pointers)
	return pointers, nil
}

type pointerCodec struct{}

// encode returns the encoded pointers, in buf's memory when it fits.
func (f *pointerCodec) encode(buf []byte, ptrs []pointer) []byte {
	size := len(ptrs) * pointerByteSize
	b := slices.Grow(buf[:0], size)[:size]
	for i, ptr := range ptrs {
		base := i * pointerByteSize
		binary.LittleEndian.PutUint64(b[base:base+8], uint64(ptr.Start))
		binary.LittleEndian.PutUint64(b[base+8:base+16], uint64(ptr.End))
		binary.LittleEndian.PutUint16(b[base+16:base+18], ptr.fileKey)
		binary.LittleEndian.PutUint32(b[base+18:base+22], ptr.offset)
		binary.LittleEndian.PutUint32(b[base+22:base+26], ptr.size)
	}

	return b
}

func (f *pointerCodec) decode(b []byte) []pointer {
	if len(b) == 0 {
		return []pointer{}
	}

	pointers := make([]pointer, len(b)/pointerByteSize)
	for i := range len(b) / pointerByteSize {
		base := i * pointerByteSize
		pointers[i] = pointer{
			Start:   telem.TimeStamp(binary.LittleEndian.Uint64(b[base : base+8])),
			End:     telem.TimeStamp(binary.LittleEndian.Uint64(b[base+8 : base+16])),
			fileKey: binary.LittleEndian.Uint16(b[base+16 : base+18]),
			offset:  binary.LittleEndian.Uint32(b[base+18 : base+22]),
			size:    binary.LittleEndian.Uint32(b[base+22 : base+26]),
		}
	}
	return pointers
}
