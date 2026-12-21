// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package convert reads a root of the old layout and builds the state of its first
// head. It reads only the metadata files, the numbered .domain files, and the
// N.domain_temp of an N.domain that is missing. It writes nothing, and uses the bytes
// of an old file only when two reads of them agree.
package convert

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"path"
	"slices"
	"strconv"
	"sync"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/meta"
	"github.com/synnaxlabs/cesium/internal/migrate"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
	"golang.org/x/sync/errgroup"
)

// Config is the configuration of Read.
type Config struct {
	alamos.Instrumentation
	// FS is the root of the database.
	//
	// [REQUIRED]
	FS xfs.FS
	// Codec decodes the meta.json file of each channel.
	//
	// [REQUIRED]
	Codec encoding.Decoder
	// Intents are the keys of the live delete intents of the old layout.
	//
	// [OPTIONAL]
	Intents []uint32
	// Pointers is the most pointers of a segment that Read builds: the bound at which
	// the state seals a segment, so that a compaction can replace each one.
	//
	// [REQUIRED]
	Pointers int
}

// Plan is what Read builds from a root of the old layout.
type Plan struct {
	// Snapshot is the state of the first head.
	Snapshot *state.Snapshot
	// Channels are the channels with storage, in rising order of key.
	Channels []channel.Channel
	// Unread are the old files that Read left unread, in rising order of key, then of
	// file number, with the index.domain of a key first.
	Unread []UnreadFile
	// Skipped are the channel directories that Read skipped, in rising order of key.
	Skipped []SkippedChannel
}

// SkippedChannel is a channel directory that Read skipped, so no sample of it converts.
type SkippedChannel struct {
	// Key is the key that names the directory, which the root holds.
	Key uint32
	// Cause is why Read skipped the directory.
	Cause error
}

// UnreadFile is an old file with no two agreeing reads in three, which Read left
// unread: its channel converts without the samples of the file.
type UnreadFile struct {
	// Key is the key of the channel of the file.
	Key uint32
	// Name is the path of the file from the root.
	Name string
	// TimeRange is the time range of the pointers to the file. It is zero for an
	// index.domain, whose pointers are unread.
	TimeRange telem.TimeRange
}

// Read builds the state of a root of the old layout. The pointers of each old data file
// make sealed version 0 segments of at most cfg.Pointers pointers each, in file order,
// and each old index pointer takes one alignment number. Read also returns the channel
// of each directory whose meta.json names a channel with storage. It skips a virtual
// channel, and logs the key of each directory that it skips, as the old layout's Open
// does: for a meta.json that is missing, is invalid, or has no two agreeing reads in
// three, and for a channel whose index it skips. It leaves unread, and logs, an
// index.domain or old data file with no two agreeing reads in three, and converts the
// channel without the samples of that file. It cuts, and logs, what an old file cannot
// hold or time: a pointer past the end of its file, index stamps outside their
// pointer's time range or at or below the stamps before them, and data samples with no
// stamps. Where a torn index.domain or an old delete left a record wrong, it puts the
// record right by the stamps of the index, and cuts or drops, and logs, what they do
// not place.
func Read(cfg Config) (*Plan, error) {
	v := validate.New()
	v.NotNil("fs", cfg.FS)
	v.NotNil("codec", cfg.Codec)
	v.Positive("pointers", cfg.Pointers)
	if err := v.Error(); err != nil {
		return nil, err
	}
	unread := set.New[fileKey]()
	for {
		r := &reader{
			Config: cfg,
			w:      &warnings{},
			unread: unread,
			ptrs:   make(map[uint32][]pointer),
			clocks: make(map[uint32]*clock),
			segs:   make(map[uint32]map[uint16][]state.Pointer),
			ranges: make(map[fileKey]telem.TimeRange),
			next:   1,
		}
		err := r.read()
		var u *unreadError
		if errors.As(err, &u) && !unread.Contains(u.at) {
			// Every read of the file starts again without it, so no piece of the
			// state comes from its bytes.
			unread.Add(u.at)
			continue
		}
		if err != nil {
			return nil, err
		}
		unreadFiles := r.unreadFiles()
		for _, u := range unreadFiles {
			r.w.warn(
				u.Key,
				"left an old file unread, with no two agreeing reads in three, and "+
					"converted the channel without its samples",
				zap.String("file", u.Name),
				zap.Stringer("start", u.TimeRange.Start),
				zap.Stringer("end", u.TimeRange.End),
			)
		}
		for _, w := range r.w.l {
			r.L.Warn(w.msg, slices.Concat([]zap.Field{
				zap.Uint32("key", w.key),
				zap.String("channel", r.names[w.key]),
			}, w.fields)...)
		}
		return &Plan{
			Snapshot: r.snapshot(),
			Channels: r.channels,
			Unread:   unreadFiles,
			Skipped:  r.skipped,
		}, nil
	}
}

// Skips reports whether the old layout's Open skips the channel directory of key as
// invalid, as Read does: for a meta.json that is missing, is invalid, or has no two
// agreeing reads in three, and for a channel with storage whose index it skips. It
// reports false for a virtual channel and for a channel that the old open ignores.
func Skips(cfg Config, key uint32) (bool, error) {
	r := &reader{Config: cfg}
	d := dir{key: key}
	if err := r.readMeta(&d); err != nil {
		return false, err
	}
	if skipped := d.missing || d.unread || d.invalid != nil; skipped || !d.kept ||
		d.ch.IsIndex {
		return skipped, nil
	}
	idx := dir{key: d.ch.Index}
	if err := r.readMeta(&idx); err != nil {
		return false, err
	}
	return !idx.kept || !idx.ch.IsIndex, nil
}

// warnings holds the warnings of one pass of Read, which Read logs only for the pass
// that it keeps, with the key and the name of the channel of each. It is safe for
// concurrent use.
type warnings struct {
	mu sync.Mutex
	l  []warning
}

// warning is a warning about the channel of key.
type warning struct {
	key    uint32
	msg    string
	fields []zap.Field
}

func (w *warnings) warn(key uint32, msg string, fields ...zap.Field) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.l = append(w.l, warning{key: key, msg: msg, fields: fields})
}

// fileKey names old data file file of key. File zero is the index.domain of key.
type fileKey struct {
	key  uint32
	file uint16
}

// unreadError is the error of an old data file with no two agreeing reads in three.
type unreadError struct {
	at  fileKey
	err error
}

func (e *unreadError) Error() string { return e.err.Error() }

func (e *unreadError) Unwrap() error { return e.err }

// reader holds what Read has read so far.
type reader struct {
	Config
	w *warnings
	// unread holds the old data files that Read leaves unread.
	unread   set.Set[fileKey]
	channels []channel.Channel
	skipped  []SkippedChannel
	// names holds the name that the meta.json of each key gives, when it gives one.
	names map[uint32]string
	// ptrs holds the old pointers of each channel, in the order of its index.domain.
	ptrs   map[uint32][]pointer
	clocks map[uint32]*clock
	// segs holds the pointers of each key, by old file number.
	segs map[uint32]map[uint16][]state.Pointer
	// ranges holds the time range of the pointers of each unread file.
	ranges map[fileKey]telem.TimeRange
	// next is the next alignment number.
	next uint64
}

// read reads the channels, then numbers the stretches of each index, then splits the
// pointers of each data key, then drops the pointers whose bytes overlap.
func (r *reader) read() error {
	if err := r.list(); err != nil {
		return err
	}
	if err := r.indexes(); err != nil {
		return err
	}
	if r.next > uint64(telem.LeadingDomain) {
		return errors.Newf(
			"the old layout has %d stretches, above %d",
			r.next-1,
			telem.LeadingDomain-1,
		)
	}
	if err := r.splitData(); err != nil {
		return err
	}
	r.dropOverlaps()
	return nil
}

// dropOverlaps drops each pointer whose bytes start before the end of the pointer
// before it in its old file, which only a corrupt index.domain holds, so that the
// pointers of each file lie apart. It runs on the indexes first, and then drops each
// data pointer that a dropped index pointer times.
func (r *reader) dropOverlaps() {
	gone := set.New[uint32]()
	for _, index := range []bool{true, false} {
		for _, ch := range r.channels {
			if ch.IsIndex != index {
				continue
			}
			for n, ptrs := range r.segs[ch.Key] {
				r.segs[ch.Key][n] = r.dropOverlapsIn(ch, n, ptrs, gone)
			}
		}
	}
}

// dropOverlapsIn returns the pointers of old file n of ch that dropOverlaps keeps, in
// offset order. It adds the alignment number of each index pointer that it drops to
// gone.
func (r *reader) dropOverlapsIn(
	ch channel.Channel,
	n uint16,
	ptrs []state.Pointer,
	gone set.Set[uint32],
) []state.Pointer {
	slices.SortFunc(ptrs, func(a, b state.Pointer) int {
		return cmp.Compare(a.Offset, b.Offset)
	})
	var (
		kept = ptrs[:0]
		end  uint32
	)
	for _, p := range ptrs {
		num := p.Alignment.DomainIndex()
		switch {
		case !ch.IsIndex && gone.Contains(num):
			r.w.warn(
				ch.Key,
				"dropped a data pointer whose index pointer the conversion dropped",
				zap.String("file", fileName(ch.Key, n)),
				zap.Uint32("offset", p.Offset),
				zap.Uint32("samples", p.Samples),
			)
		case p.Offset < end:
			if ch.IsIndex {
				gone.Add(num)
			}
			r.w.warn(
				ch.Key,
				"dropped a pointer whose bytes the pointer before it in its file holds",
				zap.String("file", fileName(ch.Key, n)),
				zap.Uint32("offset", p.Offset),
				zap.Uint32("end", end),
				zap.Uint32("samples", p.Samples),
			)
		default:
			kept, end = append(kept, p), p.Offset+p.Length
		}
	}
	return kept
}

// each runs f for each index below n, readWidth at a time, and returns the error of the
// lowest index that failed.
func each(n int, f func(i int) error) error {
	errs := make([]error, n)
	var g errgroup.Group
	g.SetLimit(readWidth)
	for i := range n {
		g.Go(func() error {
			errs[i] = f(i)
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return err
	}
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// readWidth is the most channel directories that Read reads at once. On a cold disk
// each small old file is a random read, and many at once keep the disk busy.
const readWidth = 32

// dir is what Read reads of one channel directory.
type dir struct {
	key uint32
	ch  channel.Channel
	// name is the name that the meta.json gives, or empty.
	name string
	// kept is true for a channel with storage. missing is true for a directory with no
	// meta.json, and unread for one whose meta.json has no two agreeing reads in three.
	// noIndex is true for a channel with storage whose index Read skips.
	kept, missing, unread, noIndex bool
	// invalid is the error of a meta.json that does not decode or validate, or that
	// names another key.
	invalid error
	ptrs    []pointer
	ranges  map[fileKey]telem.TimeRange
}

// list reads the channel of each directory that a key names, then the old pointers of
// each channel whose index Read keeps, readWidth directories at a time.
func (r *reader) list() error {
	infos, err := r.FS.List("")
	if err != nil {
		return err
	}
	var dirs []dir
	for _, info := range infos {
		// The old layout names the directory of key K exactly as FormatUint writes K,
		// so a name such as 07 is not a channel directory.
		key, err := strconv.ParseUint(info.Name(), 10, 32)
		if err == nil && info.IsDir() &&
			strconv.FormatUint(key, 10) == info.Name() {
			dirs = append(dirs, dir{key: uint32(key)})
		}
	}
	if err = each(
		len(dirs),
		func(i int) error { return r.readMeta(&dirs[i]) },
	); err != nil {
		return err
	}
	indexes := set.New[uint32]()
	for _, d := range dirs {
		if d.kept && d.ch.IsIndex {
			indexes.Add(d.key)
		}
	}
	if err = each(len(dirs), func(i int) (err error) {
		d := &dirs[i]
		d.noIndex = d.kept && !d.ch.IsIndex && !indexes.Contains(d.ch.Index)
		if d.kept && !d.noIndex {
			d.ptrs, d.ranges, err = r.pointers(d.ch)
		}
		return err
	}); err != nil {
		return err
	}
	r.keep(dirs)
	return nil
}

// keep adds the channel of each kept directory of dirs, and each directory that it
// skips with a warning, in rising order of key.
func (r *reader) keep(dirs []dir) {
	slices.SortFunc(dirs, func(a, b dir) int { return cmp.Compare(a.key, b.key) })
	r.names = make(map[uint32]string, len(dirs))
	skip := func(d dir, cause error, msg string, fields ...zap.Field) {
		r.w.warn(d.key, msg, fields...)
		r.skipped = append(r.skipped, SkippedChannel{Key: d.key, Cause: cause})
	}
	for _, d := range dirs {
		r.names[d.key] = d.name
		switch {
		case d.missing:
			skip(
				d,
				errors.New("no meta.json"),
				"skipped a channel directory with no meta.json",
			)
		case d.unread:
			skip(
				d,
				errors.New("its meta.json has no two agreeing reads in three"),
				"skipped a channel directory whose meta.json has no two agreeing reads "+
					"in three",
			)
		case d.invalid != nil:
			skip(
				d,
				d.invalid,
				"skipped a channel directory whose meta.json is invalid",
				zap.Error(d.invalid),
			)
		case d.noIndex:
			skip(
				d,
				errors.Newf("its index, channel %d, does not convert", d.ch.Index),
				"skipped a channel directory whose index does not convert",
				zap.Uint32("index", d.ch.Index),
			)
		case d.kept:
			r.channels, r.ptrs[d.key] = append(r.channels, d.ch), d.ptrs
			maps.Copy(r.ranges, d.ranges)
		}
	}
}

// readMeta reads the channel of d. It marks d invalid for a meta.json that the old
// layout's Open skips as invalid.
func (r *reader) readMeta(d *dir) (err error) {
	name := path.Join(strconv.FormatUint(uint64(d.key), 10), meta.File)
	ok, err := r.FS.Exists(name)
	if d.missing = !ok; !ok || err != nil {
		return err
	}
	d.ch, d.name, d.kept, err = r.channel(d.key, name)
	switch {
	case errors.Is(err, errDisagree):
		d.unread, err = true, nil
	case errors.Is(err, meta.ErrInvalid):
		d.invalid, err = err, nil
	}
	return err
}

// named is the name field of an old meta.json file, which Cesium after v0.62 no longer
// keeps but which names the channel in the warnings of a cut.
type named struct {
	Name string `json:"name"`
}

// channel decodes the meta.json file name of key and migrates it as the old open does.
// It returns the name that the file gives, and false for a channel that the old open
// ignores and for a virtual channel. Its error wraps meta.ErrInvalid for a file that
// does not decode or validate, or that names another key.
func (r *reader) channel(
	key uint32,
	name string,
) (channel.Channel, string, bool, error) {
	b, err := r.readFile(name)
	if err != nil {
		return channel.Channel{}, "", false, err
	}
	var (
		ch channel.Channel
		n  named
	)
	if err = r.Codec.Decode(b, &ch); err == nil {
		err = r.Codec.Decode(b, &n)
	}
	if err != nil {
		return channel.Channel{}, "", false, errors.Mark(
			errors.Wrapf(err, "decode of %s", name),
			meta.ErrInvalid,
		)
	}
	sub, err := r.FS.Sub(strconv.FormatUint(uint64(key), 10))
	if err != nil {
		return channel.Channel{}, "", false, err
	}
	s := migrate.Migrate(migrate.DBState{Channel: ch, FS: sub})
	if s.ShouldIgnoreChannel || s.Channel.Virtual {
		return channel.Channel{}, "", false, nil
	}
	switch err = s.Channel.Validate(); {
	case err != nil:
		return channel.Channel{}, "", false, errors.Mark(
			errors.Wrapf(err, "%s", name),
			meta.ErrInvalid,
		)
	case s.Channel.Key != key:
		return channel.Channel{}, "", false, errors.Mark(
			errors.Newf("%s holds key %d", name, s.Channel.Key),
			meta.ErrInvalid,
		)
	case telem.CodeOf(s.Channel.DataType) == telem.DataTypeCodeUnknown:
		return channel.Channel{}, "", false, errors.Mark(
			errors.Newf(
				"%s has data type %s, which has no type code",
				name,
				s.Channel.DataType,
			),
			meta.ErrInvalid,
		)
	}
	return s.Channel, n.Name, true, nil
}

// pointerSize is the size of a pointer in an old index.domain file.
const pointerSize = 26

// pointer is a pointer of an old index.domain file. Its time range does not hold
// stamps: end is exclusive, and the old writer can start or end a range between
// samples. cut is true when the pointer can hold another number of samples than its
// range has stamps, as when it ended past its file. tear is how many bytes of its
// record lie before the sector edge that splits it, or zero: after a power loss, the
// bytes on each side can come from two writes. final is true for the last record of its
// index.domain.
type pointer struct {
	start, end   telem.TimeStamp
	file         uint16
	offset, size uint32
	cut          bool
	tear         uint8
	final        bool
}

func (p pointer) timeRange() telem.TimeRange {
	return telem.TimeRange{Start: p.start, End: p.end}
}

// pointers reads the pointers of ch, in the order of its index.domain, and the time
// range of the pointers of each file of ch that Read leaves unread. A pointer of an
// unread file keeps no sample. A pointer that ends past its file keeps the whole
// samples inside the file. A pointer that keeps no sample goes. For an index it stays
// as a mark with no stamps over its time range, and a data pointer torn in its size
// stays too, since that size can be wrong. It returns an error when a pointer holds no
// whole number of samples.
func (r *reader) pointers(
	ch channel.Channel,
) (_ []pointer, _ map[fileKey]telem.TimeRange, err error) {
	key := ch.Key
	b, err := r.readFile(fileName(key, 0))
	if errors.Is(err, os.ErrNotExist) {
		r.w.warn(
			key,
			"converted a channel with no samples, since it has no index.domain file",
		)
		return nil, nil, nil
	}
	if errors.Is(err, errDisagree) {
		return nil, map[fileKey]telem.TimeRange{{key: key}: {}}, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var density telem.Density
	switch {
	case ch.IsIndex:
		density = stampSize
	case !ch.DataType.IsVariable():
		density = ch.DataType.Density()
	}
	h := &handle{fs: r.FS, w: r.w}
	defer func() { err = errors.Join(err, h.close()) }()
	var (
		ptrs = make([]pointer, 0, len(b)/pointerSize)
		f    = keyFiles{key: key, density: density, sizes: make(map[uint16]int64)}
	)
	if err = r.findCompacted(h, &f, b); err != nil {
		return nil, nil, err
	}
	for i := 0; i+pointerSize <= len(b); i += pointerSize {
		p := decodePointer(b[i:])
		p.tear, p.final = tearAt(i), i+2*pointerSize > len(b)
		if p.size == 0 && (ch.IsIndex || !p.sizeTorn()) {
			if p.file == 0 || p.start >= p.end || p.sizeTorn() {
				h.tornWarn(key, dropped, p)
			}
			continue
		}
		if density != 0 && int64(p.size)%int64(density) != 0 {
			return nil, nil, errors.Newf(
				"a pointer of key %d at %d of %s holds %d bytes, not whole samples",
				key,
				p.offset,
				fileName(key, p.file),
				p.size,
			)
		}
		if at, ok := f.packed[p.file]; ok {
			f.packed[p.file] = at + int64(p.size)
			if int64(p.offset) != at {
				h.tornWarn(key, compacted, p)
				p.size, p.cut = 0, true
			}
		}
		if !p.cut {
			if p, err = r.fit(h, &f, p); err != nil {
				return nil, nil, err
			}
		}
		// A pointer of an unread file, or of no file, has no size to win back.
		if p.size > 0 || ch.IsIndex || p.sizeTorn() && p.file != 0 &&
			!r.unread.Contains(fileKey{key: key, file: p.file}) {
			ptrs = append(ptrs, p)
		}
	}
	return ptrs, f.ranges, nil
}

// keyFiles holds what pointers learns of the old data files of one key: the length of
// each file, the time range of the pointers of each file that Read leaves unread, and
// where the next pointer of each compacted file starts in that file.
type keyFiles struct {
	key     uint32
	density telem.Density
	sizes   map[uint16]int64
	ranges  map[fileKey]telem.TimeRange
	packed  map[uint16]int64
}

// compacted is the warning for a pointer that findCompacted shows the bytes of moved.
const compacted = "dropped a pointer whose bytes an old compaction moved after its " +
	"index.domain was stored"

// findCompacted finds each data file of f.key that an old compaction rewrote after the
// last store of index.domain b, and adds it to f.packed. The old layout compacts a file
// by copying the bytes of its pointers back to back in index order, then moves their
// offsets in memory only, so a crash before the next store keeps the old offsets. Such
// a
// file has a pointer that ends past it, while the bytes of all its pointers fit in it.
// The pointers before the first compacted gap kept their offsets, and each other one
// reads the bytes of a later pointer.
func (r *reader) findCompacted(h *handle, f *keyFiles, b []byte) error {
	var (
		held = make(map[uint16]int64)
		past = make(map[uint16]bool)
		torn = make(map[uint16]bool)
	)
	for i := 0; i+pointerSize <= len(b); i += pointerSize {
		p := decodePointer(b[i:])
		p.tear = tearAt(i)
		if p.file == 0 || r.unread.Contains(fileKey{key: f.key, file: p.file}) {
			continue
		}
		if p.sizeTorn() {
			torn[p.file] = true
			continue
		}
		size, err := f.length(h, p.file)
		if err != nil {
			return err
		}
		held[p.file] += int64(p.size)
		if int64(p.offset)+int64(p.size) > size {
			past[p.file] = true
		}
	}
	for n := range past {
		if torn[n] || held[n] > f.sizes[n] {
			continue
		}
		if f.packed == nil {
			f.packed = make(map[uint16]int64)
		}
		f.packed[n] = 0
	}
	return nil
}

// length returns the length of old data file n of f.key, and warns once when an old
// compaction left both copies of it.
func (f *keyFiles) length(h *handle, n uint16) (int64, error) {
	if size, ok := f.sizes[n]; ok {
		return size, nil
	}
	size, err := h.size(f.key, n)
	if err != nil {
		return 0, err
	}
	if err = h.warnBoth(f.key, n); err != nil {
		return 0, err
	}
	f.sizes[n] = size
	return size, nil
}

// fit returns pointer p of f.key as Read keeps it. A pointer of data file 0, which the
// old layout never wrote, keeps no sample. A pointer of an unread file keeps no sample,
// and its time range goes into f.ranges. A pointer that ends past its file keeps the
// whole samples inside the file.
func (r *reader) fit(h *handle, f *keyFiles, p pointer) (pointer, error) {
	if p.file == 0 {
		r.w.warn(
			f.key,
			"cut a pointer that names data file 0, which the old layout never wrote",
			zap.Uint32("offset", p.offset),
			zap.Uint32("bytes", p.size),
		)
		p.size = 0
		return p, nil
	}
	at := fileKey{key: f.key, file: p.file}
	if r.unread.Contains(at) {
		tr := p.timeRange()
		if prev, ok := f.ranges[at]; ok {
			tr = prev.Union(tr)
		} else if f.ranges == nil {
			f.ranges = make(map[fileKey]telem.TimeRange)
		}
		f.ranges[at] = tr
		p.size = 0
		return p, nil
	}
	size, err := f.length(h, p.file)
	if err != nil {
		return pointer{}, err
	}
	if int64(p.offset)+int64(p.size) <= size {
		return p, nil
	}
	return h.cutPastFile(f.key, p, size, f.density)
}

// decodePointer decodes the pointer at the start of b, an index.domain record.
func decodePointer(b []byte) pointer {
	return pointer{
		start:  telem.TimeStamp(binary.LittleEndian.Uint64(b)),
		end:    telem.TimeStamp(binary.LittleEndian.Uint64(b[8:])),
		file:   binary.LittleEndian.Uint16(b[16:]),
		offset: binary.LittleEndian.Uint32(b[18:]),
		size:   binary.LittleEndian.Uint32(b[22:]),
	}
}

// size returns the length of old data file n of key, as OldFS opens it. A missing file
// has length zero.
func (h *handle) size(key uint32, n uint16) (int64, error) {
	info, err := OldFS{FS: h.fs}.Stat(fileName(key, n))
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

// warnBoth warns when an old compaction left both N.domain and N.domain_temp of old
// data file n of key. Read keeps N.domain at its stored offsets, but the old pointers
// can match either file.
func (h *handle) warnBoth(key uint32, n uint16) error {
	name := fileName(key, n)
	for _, f := range []string{name, name + TempSuffix} {
		if ok, err := h.fs.Exists(f); err != nil || !ok {
			return err
		}
	}
	h.w.warn(
		key,
		"read a data file that an old compaction did not finish; its values can be "+
			"wrong",
		zap.String("file", name),
		zap.String("copy", name+TempSuffix),
	)
	return nil
}

// fileName returns the name of old data file n of key, or of its index.domain for n
// zero: the old layout numbers its data files from 1.
func fileName(key uint32, n uint16) string {
	if n == 0 {
		return fmt.Sprintf("%d/index.domain", key)
	}
	return fmt.Sprintf("%d/%d.domain", key, n)
}

// readFile returns the bytes of the file name once two whole reads of it agree. It is
// safe for concurrent use.
func (r *reader) readFile(name string) ([]byte, error) {
	info, err := r.FS.Stat(name)
	if err != nil {
		return nil, err
	}
	f, err := r.FS.Open(name, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	b, err := agreed(f, name, 0, int(info.Size()))
	return b, errors.Join(err, f.Close())
}

// unreadFiles returns the files that r left unread, in the order of Plan.Unread.
func (r *reader) unreadFiles() []UnreadFile {
	at := slices.SortedFunc(maps.Keys(r.ranges), func(a, b fileKey) int {
		return cmp.Or(cmp.Compare(a.key, b.key), cmp.Compare(a.file, b.file))
	})
	files := make([]UnreadFile, len(at))
	for i, a := range at {
		files[i] = UnreadFile{
			Key:       a.key,
			Name:      fileName(a.key, a.file),
			TimeRange: r.ranges[a],
		}
	}
	return files
}

// handle reads old data files of fs as OldFS opens them, and keeps the last file it
// read open until the next one or close. It adds each cut to w. A handle serves one
// goroutine.
type handle struct {
	fs xfs.FS
	w  *warnings
	f  xfs.File
	at fileKey
	// seen holds the single stamps that the handle read, when it is not nil.
	seen map[int64]telem.TimeStamp
}

// cutPastFile cuts p, a pointer of key that ends past size, the length of its file, to
// the whole samples of density inside the file, and logs the cut. A cut to no sample
// leaves p.size zero. A density of zero is a variable type.
func (h *handle) cutPastFile(
	key uint32,
	p pointer,
	size int64,
	density telem.Density,
) (pointer, error) {
	kept, err := h.inside(key, p.file, int64(p.offset), size, density)
	if err != nil {
		return pointer{}, err
	}
	h.w.warn(
		key,
		"cut a pointer that ends past its file to the whole samples inside it",
		zap.String("file", fileName(key, p.file)),
		zap.Int64("end", int64(p.offset)+int64(p.size)),
		zap.Int64("length", size),
		zap.Int64("kept", kept),
	)
	p.size, p.cut = uint32(kept), true
	return p, nil
}

// inside returns the bytes of the whole samples of density from off of old data file
// file of key that end by size, its length. A density of zero is a variable type, whose
// length prefixes it walks.
func (h *handle) inside(
	key uint32,
	file uint16,
	off, size int64,
	density telem.Density,
) (int64, error) {
	switch {
	case off >= size:
		return 0, nil
	case density != 0:
		return (size - off) / int64(density) * int64(density), nil
	}
	end := uint32(min(size, math.MaxUint32))
	_, kept, err := h.walk(key, file, uint32(off), end, math.MaxUint32)
	return int64(kept), err
}

// read returns n bytes at off of old data file file of key once two reads agree. With
// no two agreeing reads in three, it returns an *unreadError.
func (h *handle) read(key uint32, file uint16, off int64, n int) ([]byte, error) {
	at := fileKey{key: key, file: file}
	if h.f == nil || h.at != at {
		if err := h.close(); err != nil {
			return nil, err
		}
		f, err := OldFS{FS: h.fs}.Open(fileName(key, file), os.O_RDONLY)
		if err != nil {
			return nil, err
		}
		h.f, h.at = f, at
	}
	b, err := agreed(h.f, fileName(key, file), off, n)
	if errors.Is(err, errDisagree) {
		return nil, &unreadError{at: at, err: err}
	}
	return b, err
}

func (h *handle) close() error {
	if h.f == nil {
		return nil
	}
	f := h.f
	h.f = nil
	return f.Close()
}

// errDisagree is the error of bytes with no two agreeing reads in three.
var errDisagree = errors.Wrap(place.ErrCorrupt, "no two agreeing reads in three")

// agreed reads n bytes at off of f, the file name, and returns them once two reads
// agree. With no two agreeing reads in three, it returns an error that wraps
// errDisagree and names the file.
func agreed(f xfs.File, name string, off int64, n int) ([]byte, error) {
	reads := make([][]byte, 0, 3)
	for range 3 {
		b := make([]byte, n)
		if got, err := f.ReadAt(b, off); got < n {
			return nil, errors.Wrapf(
				cmp.Or(err, io.ErrUnexpectedEOF),
				"read of %d bytes at %d of %s",
				n,
				off,
				name,
			)
		}
		for _, prev := range reads {
			if bytes.Equal(b, prev) {
				return b, nil
			}
		}
		reads = append(reads, b)
	}
	return nil, errors.Wrapf(errDisagree, "%d bytes at %d of %s", n, off, name)
}

// add appends ps to the pointers of old file n of key.
func (r *reader) add(key uint32, n uint16, ps ...state.Pointer) {
	files := r.segs[key]
	if files == nil {
		files = make(map[uint16][]state.Pointer)
		r.segs[key] = files
	}
	files[n] = append(files[n], ps...)
}

// snapshot returns the state of what r read: the segments of each key in rising order
// of old file number and then of offset, from identity 1.
func (r *reader) snapshot() *state.Snapshot {
	s := &state.Snapshot{
		Intents: slices.Compact(slices.Sorted(slices.Values(r.Intents))),
	}
	var id uint64
	for _, ch := range r.channels {
		files := r.segs[ch.Key]
		var segs []state.Segment
		for _, n := range slices.Sorted(maps.Keys(files)) {
			for part := range slices.Chunk(files[n], r.Pointers) {
				last := part[len(part)-1]
				id++
				segs = append(segs, state.Segment{
					ID:       id,
					Clock:    ch.Clock(),
					File:     n,
					DataType: uint8(telem.CodeOf(ch.DataType)),
					Sealed:   true,
					Length:   last.Offset + last.Length,
					Pointers: state.NewPointers(part...),
				})
			}
		}
		if len(segs) > 0 {
			s.Channels = append(s.Channels, state.NewChannel(ch.Key, segs...))
		}
	}
	s.Limits = state.Limits{Segments: id + 1, Alignments: r.next}
	return s
}
