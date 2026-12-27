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
	"io"
	"sync"

	"github.com/synnaxlabs/cesium/internal/convert"
	"github.com/synnaxlabs/cesium/internal/names"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/invariants"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
)

const (
	// handleLimit is the most segment files that the database holds open.
	handleLimit = 1024
	// syncWidth is the most segment and directory syncs that run at once.
	syncWidth = 32
	// blockCacheSize is the budget of the cache of checked blocks that readers share.
	blockCacheSize = 64 << 20
)

// files opens the segment files of a database, and the old data files that hold its
// version 0 segments, under one limit of open files.
type files struct {
	fs     xfs.FS
	budget *segment.Budget
	// db is the identity of the database, which each segment file carries.
	db uint64
	// readers pools the checked segment readers.
	readers sync.Pool
	// blocks is the cache of checked blocks that the readers share, or nil when reads
	// are not checked.
	blocks *segment.Cache
	// mu guards handles.
	mu sync.RWMutex
	// handles holds the read handles of each segment file that hold opened, by key and
	// segment ID, until the file is removed or files closes. A key with no handle has
	// no entry.
	handles map[ChannelKey]map[uint64]*fileHandles
}

// newFiles returns the files of database db in fs, whose syncs exec runs. checked
// reports whether reads check the blocks that they read.
func newFiles(
	fs xfs.FS,
	db uint64,
	exec func(f func()),
	checked bool,
) (*files, error) {
	budget, err := segment.NewBudget(handleLimit, syncWidth, exec)
	if err != nil {
		return nil, err
	}
	f := &files{
		fs:      fs,
		budget:  budget,
		db:      db,
		handles: make(map[ChannelKey]map[uint64]*fileHandles),
	}
	if checked {
		f.blocks = segment.NewCache(blockCacheSize)
	}
	f.readers.New = func() any { return segment.NewReader(f.blocks) }
	return f, nil
}

// checked reports whether reads check the blocks that they read.
func (f *files) checked() bool { return f.blocks != nil }

// data returns the file system that opens the data file of a segment whose old data
// file is n: convert.OldFS for a version 0 segment, and that of f otherwise.
func (f *files) data(n uint16) xfs.FS {
	if n != 0 {
		return convert.OldFS{FS: f.fs}
	}
	return f.fs
}

// open returns a handle of its own of the file of seg, a segment of key, which opens on
// the first call that uses it. The caller closes it.
func (f *files) open(key ChannelKey, seg state.Segment) *segment.Handle {
	return f.budget.Open(f.data(seg.File), names.Data(key, seg.ID, seg.File))
}

// create creates the file of segment id of key and returns its handle, which stays open
// outside the limit of f until Close.
func (f *files) create(key ChannelKey, id uint64) (*segment.Handle, error) {
	return f.budget.CreateHeld(f.fs, names.Segment(key, id))
}

// reopen opens the file of segment id of key for more writes and returns its handle,
// which stays open outside the limit of f until Close.
func (f *files) reopen(key ChannelKey, id uint64) (*segment.Handle, error) {
	return f.budget.OpenHeld(f.fs, names.Segment(key, id))
}

// remove removes the file of segment id of key. old is the old data file of a version 0
// segment and zero otherwise. closeSegment must come first.
func (f *files) remove(key ChannelKey, id uint64, old uint16) error {
	return f.data(old).Remove(names.Data(key, id, old))
}

// sync makes each write to h that returned before the call durable.
func (f *files) sync(h *segment.Handle) error {
	return f.budget.Sync([]*segment.Handle{h})
}

// syncEach syncs each handle of hs as sync does. It returns the error of each at its
// index in hs, nil when its sync succeeded.
func (f *files) syncEach(hs []*segment.Handle) []error { return f.budget.SyncEach(hs) }

// heldFile is a segment file that hold keeps open for one read, through ReaderAt.
type heldFile struct {
	ReaderAt io.ReaderAt
	of       *fileHandles
	h        *segment.Handle
}

// release ends the read. The file must not be used after it.
func (h heldFile) release() {
	h.h.Release()
	h.of.give(h.h)
}

// hold opens the file of seg, a segment of key, for one read, and keeps it open until
// its release. Later reads of the segment use the handle again.
func (f *files) hold(key ChannelKey, seg state.Segment) (heldFile, error) {
	of := f.handlesOf(key, seg.ID, seg.File)
	h := of.take(f.budget, f.data(seg.File))
	r, err := h.Hold()
	if err != nil {
		of.give(h)
		return heldFile{}, err
	}
	return heldFile{ReaderAt: r, of: of, h: h}, nil
}

// handlesOf returns the read handles of segment id of key, whose old data file is old
// for version 0 and zero otherwise.
func (f *files) handlesOf(key ChannelKey, id uint64, old uint16) *fileHandles {
	f.mu.RLock()
	hs := f.handles[key][id]
	f.mu.RUnlock()
	if hs != nil {
		return hs
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	segs := f.handles[key]
	if segs == nil {
		segs = make(map[uint64]*fileHandles)
		f.handles[key] = segs
	}
	if hs = segs[id]; hs == nil {
		hs = &fileHandles{name: names.Data(key, id, old)}
		hs.idle, hs.all = hs.idleArr[:0], hs.allArr[:0]
		segs[id] = hs
	}
	return hs
}

// closeSegment closes the read handles of segment id of key, if reads opened any. It
// waits for the reads that hold them.
func (f *files) closeSegment(key ChannelKey, id uint64) error {
	f.mu.Lock()
	segs := f.handles[key]
	hs := segs[id]
	delete(segs, id)
	if len(segs) == 0 {
		delete(f.handles, key)
	}
	f.mu.Unlock()
	if hs == nil {
		return nil
	}
	return hs.close()
}

// closeKey closes the read handles of every segment of key. It waits for the reads that
// hold them.
func (f *files) closeKey(key ChannelKey) error {
	f.mu.Lock()
	segs := f.handles[key]
	delete(f.handles, key)
	f.mu.Unlock()
	var err error
	for _, hs := range segs {
		err = errors.Join(err, hs.close())
	}
	return err
}

// close closes the read handles of every segment. It waits for the reads that hold
// them.
func (f *files) close() error {
	f.mu.Lock()
	m := f.handles
	f.handles = make(map[ChannelKey]map[uint64]*fileHandles)
	f.mu.Unlock()
	var err error
	for key, segs := range m {
		if invariants.Enabled && len(segs) == 0 {
			panic(errors.Newf(
				"cesium: the read handles of key %d keep an empty entry",
				key,
			))
		}
		for _, hs := range segs {
			err = errors.Join(err, hs.close())
		}
	}
	return err
}

// reader returns a segment reader from the pool, with no block held, or nil when reads
// are not checked.
func (f *files) reader() *segment.Reader {
	if !f.checked() {
		return nil
	}
	return f.decoder()
}

// decoder returns a reader of the pool whether or not reads are checked, for the stamps
// of a version 2 segment, which only a reader decodes, and for the reads of a range
// reader that reads without checks. Its reads check each block. The caller gives it
// back with giveReader.
func (f *files) decoder() *segment.Reader {
	rd, ok := f.readers.Get().(*segment.Reader)
	if !ok {
		panic("cesium: the segment reader pool holds another type")
	}
	return rd
}

// giveReader resets rd, a reader that reader or decoder returned, and gives it back to
// the pool, so the cache can drop the block that rd held.
func (f *files) giveReader(rd *segment.Reader) {
	if rd != nil {
		rd.Reset()
		f.readers.Put(rd)
	}
}

// committed returns the identity, block layout, and committed part of seg of key.
func (f *files) committed(key ChannelKey, seg state.Segment) segment.Committed {
	return committedOf(f.db, key, seg)
}

// committedOf returns the identity, block layout, and committed part of seg, a segment
// of key in database db.
func committedOf(db uint64, key ChannelKey, seg state.Segment) segment.Committed {
	return segment.Committed{
		DB:       db,
		ID:       seg.ID,
		DataType: seg.DataType,
		Clock:    seg.Clock,
		Version:  seg.Version,
		Variable: telem.DataTypeCode(seg.DataType).DataType().IsVariable(),
		Bare:     seg.Version == 0,
		Key:      key,
		Length:   int64(seg.Length),
		TailCRC:  seg.TailCRC,
	}
}

// readCommitted returns the committed part of seg, a segment of key, for a read: with
// the checksums of a version 0 segment whose checks are on, when reads are checked.
func (f *files) readCommitted(
	key ChannelKey,
	seg state.Segment,
) (segment.Committed, error) {
	if !f.checked() {
		return f.committed(key, seg), nil
	}
	return f.checkedCommitted(key, seg)
}

// checkedCommitted returns the committed part of seg, a segment of key, with the
// checksums of a version 0 segment whose checks are on.
func (f *files) checkedCommitted(
	key ChannelKey,
	seg state.Segment,
) (segment.Committed, error) {
	com := f.committed(key, seg)
	if !seg.Checked {
		return com, nil
	}
	checks, err := f.handlesOf(key, seg.ID, seg.File).loadChecks(f.fs, com)
	if err != nil {
		return segment.Committed{}, errors.Wrapf(err, "key %d", key)
	}
	com.Checks = checks
	return com, nil
}

// fileHandles holds the read handles of one segment file. A read takes one that no
// other read holds, so parallel reads never share a file.
type fileHandles struct {
	name string
	mu   sync.Mutex
	idle []*segment.Handle
	all  []*segment.Handle
	// The arrays back idle and all for one handle, so a file with one reader at a time
	// allocates no slice. A fileHandles must not be copied.
	idleArr, allArr [1]*segment.Handle
	// checks holds the checksums of a version 0 segment whose checks are on, once a
	// read loads them.
	checks *segment.Checks
}

// take returns a handle of s that no read holds, and opens a new one through b when
// every handle is in use.
func (s *fileHandles) take(b *segment.Budget, fs xfs.FS) *segment.Handle {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n := len(s.idle); n > 0 {
		h := s.idle[n-1]
		s.idle = s.idle[:n-1]
		return h
	}
	h := b.Open(fs, s.name)
	s.all = append(s.all, h)
	return h
}

// give returns h, which take returned, for another read.
func (s *fileHandles) give(h *segment.Handle) {
	s.mu.Lock()
	s.idle = append(s.idle, h)
	s.mu.Unlock()
}

// loadChecks returns the checksums of com, as readChecks does, and reads the file once
// for s.
func (s *fileHandles) loadChecks(
	fs xfs.FS,
	com segment.Committed,
) (*segment.Checks, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.checks != nil {
		return s.checks, nil
	}
	var err error
	s.checks, err = readChecks(fs, com)
	return s.checks, err
}

// readChecks returns the checksums of com, a version 0 segment whose checks are on,
// from its check file in fs. It reads the file once more when it fails its checksum,
// then returns an error that wraps place.ErrCorrupt.
func readChecks(fs xfs.FS, com segment.Committed) (*segment.Checks, error) {
	var err error
	for range 2 {
		var b []byte
		if b, err = xfs.ReadFile(fs, names.Check(com.Key, com.ID)); err != nil {
			return nil, err
		}
		var checks *segment.Checks
		if checks, err = com.DecodeChecks(b, com.Length); err == nil {
			return checks, nil
		}
	}
	return nil, err
}

// close closes every handle of s. It waits for the reads that hold them.
func (s *fileHandles) close() error {
	s.mu.Lock()
	all := s.all
	s.all, s.idle = nil, nil
	s.mu.Unlock()
	if invariants.Enabled && all == nil {
		panic(errors.Newf("cesium: the read handles of %s close twice", s.name))
	}
	var err error
	for _, h := range all {
		err = errors.Join(err, h.Close())
	}
	return err
}
