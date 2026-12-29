// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package files opens the segment files of a database: it limits the open files, and
// shares the read handles, the checked readers, and the blocks that they read.
package files

import (
	"io"
	"sync"

	"github.com/synnaxlabs/cesium/internal/channel"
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
	// SyncWidth is the most segment and directory syncs that run at once.
	SyncWidth = 32
	// blockCacheSize is the budget of the cache of checked blocks that readers share.
	blockCacheSize = 64 << 20
)

// Files opens the segment files of a database, and the old data files that hold its
// version 0 segments, under one limit of open files.
type Files struct {
	fs     xfs.FS
	budget *segment.Budget
	// DB is the identity of the database, which each segment file carries.
	DB uint64
	// readers pools the checked segment readers.
	readers sync.Pool
	// blocks is the cache of checked blocks that the readers share, or nil when reads
	// are not checked.
	blocks *segment.Cache
	// mu guards handles.
	mu sync.RWMutex
	// handles holds the read handles of each segment file that Hold opened, by key and
	// segment ID, until the file is removed or files closes. A key with no handle has
	// no entry.
	handles map[channel.Key]map[uint64]*fileHandles
}

// New returns the files of database db in fs, whose syncs exec runs. checked reports
// whether reads check the blocks that they read.
func New(
	fs xfs.FS,
	db uint64,
	exec func(f func()),
	checked bool,
) (*Files, error) {
	budget, err := segment.NewBudget(handleLimit, SyncWidth, exec)
	if err != nil {
		return nil, err
	}
	f := &Files{
		fs:      fs,
		budget:  budget,
		DB:      db,
		handles: make(map[channel.Key]map[uint64]*fileHandles),
	}
	if checked {
		f.blocks = segment.NewCache(blockCacheSize)
	}
	f.readers.New = func() any { return segment.NewReader(f.blocks) }
	return f, nil
}

// checked reports whether reads check the blocks that they read.
func (f *Files) checked() bool { return f.blocks != nil }

// Data returns the file system that opens the data file of a segment whose old data
// file is n: names.OldFS for a version 0 segment, and that of f otherwise.
func (f *Files) Data(n uint16) xfs.FS {
	if n != 0 {
		return names.OldFS{FS: f.fs}
	}
	return f.fs
}

// Open returns a handle of its own of the file of seg, a segment of key, which opens on
// the first call that uses it. The caller closes it.
func (f *Files) Open(key channel.Key, seg state.Segment) *segment.Handle {
	return f.budget.Open(f.Data(seg.File), names.Data(key, seg.ID, seg.File))
}

// Create creates the file of segment id of key and returns its handle, which stays open
// outside the limit of f until Close.
func (f *Files) Create(key channel.Key, id uint64) (*segment.Handle, error) {
	return f.budget.CreateHeld(f.fs, names.Segment(key, id))
}

// Reopen opens the file of segment id of key for more writes and returns its handle,
// which stays open outside the limit of f until Close.
func (f *Files) Reopen(key channel.Key, id uint64) (*segment.Handle, error) {
	return f.budget.OpenHeld(f.fs, names.Segment(key, id))
}

// Remove removes the file of segment id of key. old is the old data file of a version 0
// segment and zero otherwise. CloseSegment must come first.
func (f *Files) Remove(key channel.Key, id uint64, old uint16) error {
	return f.Data(old).Remove(names.Data(key, id, old))
}

// Sync makes each write to h that returned before the call durable.
func (f *Files) Sync(h *segment.Handle) error {
	return f.budget.Sync([]*segment.Handle{h})
}

// SyncEach syncs each handle of hs as Sync does. It returns the error of each at its
// index in hs, nil when its sync succeeded.
func (f *Files) SyncEach(hs []*segment.Handle) []error { return f.budget.SyncEach(hs) }

// HeldFile is a segment file that Hold keeps open for one read, through ReaderAt.
type HeldFile struct {
	ReaderAt io.ReaderAt
	of       *fileHandles
	h        *segment.Handle
}

// Release ends the read. The file must not be used after it.
func (h HeldFile) Release() {
	h.h.Release()
	h.of.give(h.h)
}

// Hold opens the file of seg, a segment of key, for one read, and keeps it open until
// its release. Later reads of the segment use the handle again.
func (f *Files) Hold(key channel.Key, seg state.Segment) (HeldFile, error) {
	of := f.handlesOf(key, seg.ID, seg.File)
	h := of.take(f.budget, f.Data(seg.File))
	r, err := h.Hold()
	if err != nil {
		of.give(h)
		return HeldFile{}, err
	}
	return HeldFile{ReaderAt: r, of: of, h: h}, nil
}

// handlesOf returns the read handles of segment id of key, whose old data file is old
// for version 0 and zero otherwise.
func (f *Files) handlesOf(key channel.Key, id uint64, old uint16) *fileHandles {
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

// CloseSegment closes the read handles of segment id of key, if reads opened any. It
// waits for the reads that hold them.
func (f *Files) CloseSegment(key channel.Key, id uint64) error {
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

// CloseKey closes the read handles of every segment of key. It waits for the reads that
// hold them.
func (f *Files) CloseKey(key channel.Key) error {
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

// Close closes the read handles of every segment. It waits for the reads that hold
// them.
func (f *Files) Close() error {
	f.mu.Lock()
	m := f.handles
	f.handles = make(map[channel.Key]map[uint64]*fileHandles)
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

// Reader returns a segment reader from the pool, with no block held, or nil when reads
// are not checked.
func (f *Files) Reader() *segment.Reader {
	if !f.checked() {
		return nil
	}
	return f.Decoder()
}

// Decoder returns a reader of the pool whether or not reads are checked, for the stamps
// of a version 2 segment and the samples of a version 5 segment, which only a reader
// decodes, and for the reads of a range reader that reads without checks. Its reads
// check each block, except those of a version 5 segment when reads are not checked. The
// caller gives it back with GiveReader.
func (f *Files) Decoder() *segment.Reader {
	rd, ok := f.readers.Get().(*segment.Reader)
	if !ok {
		panic("cesium: the segment reader pool holds another type")
	}
	rd.UseChecks(f.checked())
	return rd
}

// GiveReader resets rd, a reader that Reader or Decoder returned, and gives it back to
// the pool, so the cache can drop the block that rd held.
func (f *Files) GiveReader(rd *segment.Reader) {
	if rd != nil {
		rd.Reset()
		f.readers.Put(rd)
	}
}

// Committed returns the identity, block layout, and committed part of seg of key.
func (f *Files) Committed(key channel.Key, seg state.Segment) segment.Committed {
	return CommittedOf(f.DB, key, seg)
}

// CommittedOf returns the identity, block layout, and committed part of seg, a segment
// of key in database db.
func CommittedOf(db uint64, key channel.Key, seg state.Segment) segment.Committed {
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

// ReadCommitted returns the committed part of seg, a segment of key, for a read: with
// the checksums of a version 0 segment whose checks are on, when reads are checked.
func (f *Files) ReadCommitted(
	key channel.Key,
	seg state.Segment,
) (segment.Committed, error) {
	if !f.checked() {
		return f.Committed(key, seg), nil
	}
	return f.CheckedCommitted(key, seg)
}

// CheckedCommitted returns the committed part of seg, a segment of key, with the
// checksums of a version 0 segment whose checks are on.
func (f *Files) CheckedCommitted(
	key channel.Key,
	seg state.Segment,
) (segment.Committed, error) {
	com := f.Committed(key, seg)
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

// loadChecks returns the checksums of com, as ReadChecks does, and reads the file once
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
	s.checks, err = ReadChecks(fs, com)
	return s.checks, err
}

// ReadChecks returns the checksums of com, a version 0 segment whose checks are on,
// from its check file in fs. It reads the file once more when it fails its checksum,
// then returns an error that wraps place.ErrCorrupt.
func ReadChecks(fs xfs.FS, com segment.Committed) (*segment.Checks, error) {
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
