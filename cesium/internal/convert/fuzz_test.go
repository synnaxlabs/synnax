// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package convert_test

import (
	"cmp"
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"path"
	"slices"
	"testing"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/convert"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// fuzzPointers is the seal bound of the fuzz target, small so that its inputs split
// files into segments.
const fuzzPointers = 2

// encodePointers returns the index.domain bytes of ptrs.
func encodePointers(ptrs ...old) []byte {
	b := make([]byte, 26*len(ptrs))
	for i, p := range ptrs {
		e := b[26*i:]
		binary.LittleEndian.PutUint64(e, uint64(p.start))
		binary.LittleEndian.PutUint64(e[8:], uint64(p.end))
		binary.LittleEndian.PutUint16(e[16:], p.file)
		binary.LittleEndian.PutUint32(e[18:], p.offset)
		binary.LittleEndian.PutUint32(e[22:], p.size)
	}
	return b
}

// fuzzRoot writes an old root of index key 1, int64 key 2, and string key 3, both timed
// by key 1. ptrs and files hold the index.domain bytes and the bytes of file 1 of each
// key.
func fuzzRoot(t *testing.T, ptrs, files [3][]byte) xfs.FS {
	t.Helper()
	fs := xfs.NewMem()
	write := func(name string, b []byte) {
		t.Helper()
		sub, err := fs.Sub(path.Dir(name))
		if err != nil {
			t.Fatal(err)
		}
		f, err := sub.Open(path.Base(name), os.O_CREATE|os.O_RDWR)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.WriteAt(b, 0); err != nil {
			t.Fatal(err)
		}
		if err = f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	chs := []channel.Channel{
		idx(1),
		{Key: 2, DataType: telem.Int64T, Index: 1},
		{Key: 3, DataType: telem.StringT, Index: 1},
	}
	for i, ch := range chs {
		ch.Version = channel.Version3
		b, err := codec.Encode(ch)
		if err != nil {
			t.Fatal(err)
		}
		write(fmt.Sprintf("%d/meta.json", ch.Key), b)
		write(fmt.Sprintf("%d/index.domain", ch.Key), ptrs[i])
		write(fmt.Sprintf("%d/1.domain", ch.Key), files[i])
	}
	return fs
}

// stampAt returns the stamp at byte off of the index file b.
func stampAt(b []byte, off uint32) telem.TimeStamp {
	return telem.TimeStamp(binary.LittleEndian.Uint64(b[off:]))
}

// checkSnapshot fails t when a converted segment of s breaks the seal bound or reaches
// past its file, or when a pointer of s holds no sample, holds stamps other than those
// of index file idxFile at its alignment, or repeats stamps of the pointer before it.
func checkSnapshot(
	t *testing.T,
	s *state.Snapshot,
	sizes map[uint32]int,
	idxFile []byte,
) {
	t.Helper()
	index := make(map[uint32]state.Pointer)
	byKey := make(map[uint32][]state.Pointer)
	for _, c := range s.Channels {
		for seg := range c.All() {
			checkSegment(t, c.Key, seg, sizes[c.Key])
			for _, p := range seg.Pointers.All() {
				if c.Key == 1 {
					index[p.Alignment.DomainIndex()] = p
				}
				byKey[c.Key] = append(byKey[c.Key], p)
			}
		}
	}
	for key, ptrs := range byKey {
		slices.SortFunc(ptrs, func(a, b state.Pointer) int {
			return cmp.Compare(a.Alignment, b.Alignment)
		})
		for i, p := range ptrs {
			if i > 0 && p.First <= ptrs[i-1].Last {
				t.Fatalf(
					"pointer %+v of key %d repeats stamps of %+v",
					p,
					key,
					ptrs[i-1],
				)
			}
			if i > 0 && shareAlignments(ptrs[i-1], p) {
				t.Fatalf(
					"pointer %+v of key %d shares alignments with %+v",
					p,
					key,
					ptrs[i-1],
				)
			}
			checkStamps(t, key, p, index, idxFile)
		}
	}
}

// shareAlignments reports whether b, which sorts after a, takes a position of the index
// pointer that a takes.
func shareAlignments(a, b state.Pointer) bool {
	return a.Alignment.DomainIndex() == b.Alignment.DomainIndex() &&
		uint64(b.Alignment.SampleIndex()) <
			uint64(a.Alignment.SampleIndex())+uint64(a.Samples)
}

// checkSegment fails t when seg of key is no sealed old file 1, breaks the seal bound,
// or reaches past size, the length of its file, or when a pointer of seg holds no whole
// samples or reaches past seg.
func checkSegment(t *testing.T, key uint32, seg *state.Segment, size int) {
	t.Helper()
	if seg.Version != 0 || !seg.Sealed || seg.File != 1 {
		t.Fatalf("segment %d of key %d is no sealed old file 1", seg.ID, key)
	}
	if n := seg.Pointers.Len(); n == 0 || n > fuzzPointers {
		t.Fatalf("segment %d of key %d holds %d pointers", seg.ID, key, n)
	}
	if int(seg.Length) > size {
		t.Fatalf("segment %d of key %d ends past its file", seg.ID, key)
	}
	for _, p := range seg.Pointers.All() {
		if p.Samples == 0 || p.First > p.Last {
			t.Fatalf("pointer %+v of key %d holds no stamps", p, key)
		}
		if uint64(p.Offset)+uint64(p.Length) > uint64(seg.Length) {
			t.Fatalf("pointer %+v of key %d ends past segment %d", p, key, seg.ID)
		}
		if key != 3 && p.Length != 8*p.Samples {
			t.Fatalf("pointer %+v of key %d holds no whole samples", p, key)
		}
		// Each string starts with a 4-byte length.
		if key == 3 && p.Length/4 < p.Samples {
			t.Fatalf("pointer %+v of key %d has too few bytes", p, key)
		}
	}
}

// checkStamps fails t when p of key lies outside its pointer in index, or holds stamps
// other than those of index file idxFile at its alignment.
func checkStamps(
	t *testing.T,
	key uint32,
	p state.Pointer,
	index map[uint32]state.Pointer,
	idxFile []byte,
) {
	t.Helper()
	x, ok := index[p.Alignment.DomainIndex()]
	if !ok {
		t.Fatalf("pointer %+v of key %d has no index pointer", p, key)
	}
	from, at := x.Alignment.SampleIndex(), p.Alignment.SampleIndex()
	if at < from || at-from+p.Samples > x.Samples {
		t.Fatalf("pointer %+v of key %d is outside index pointer %+v", p, key, x)
	}
	first := x.Offset + 8*(at-from)
	if p.First != stampAt(idxFile, first) ||
		p.Last != stampAt(idxFile, first+8*(p.Samples-1)) {
		t.Fatalf("pointer %+v of key %d has other stamps than its index", p, key)
	}
}

// load fails t when the state refuses to load s.
func load(t *testing.T, s *state.Snapshot) {
	t.Helper()
	st, err := state.Open(state.Config{
		Versions: set.New[uint16](0, 1),
		Version:  testutil.Version(1),
		Append:   func(*log.Entry) {},
		Executor: func(f func()) { f() },
		OnHead:   func(uint64, *state.Snapshot) {},
		Bounds:   state.Bounds{Pointers: fuzzPointers},
		Now:      func() telem.TimeStamp { return 0 },
	}, s)
	if err != nil {
		t.Fatalf("the state refuses the converted root: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err = st.Run(ctx); err != nil {
		t.Fatal(err)
	}
}

// addRecords adds a root with one record for each sample. Sector edges split records
// 19, 39, and 59 of each key after 18, 10, and 2 of their bytes.
func addRecords(f *testing.F) {
	f.Helper()
	const n = 60
	var (
		ticks, texts = make([]byte, 0, 8*n), make([]byte, 0, 5*n)
		fixed, words = make([]old, 0, n), make([]old, 0, n)
	)
	for i := range n {
		s := telem.TimeStamp(10 * (i + 1))
		fixed = append(fixed, old{s, s + 1, 1, uint32(8 * i), 8})
		words = append(words, old{s, s + 1, 1, uint32(5 * i), 5})
		ticks, texts = append(ticks, stamps(s)...), append(texts, strs("a")...)
	}
	f.Add(
		encodePointers(fixed...),
		ticks,
		encodePointers(fixed...),
		ticks,
		encodePointers(words...),
		texts,
	)
}

// FuzzRead checks that Read never panics on an old root, and that each root it converts
// loads, and holds segments within the seal bound and pointers whose stamps are the
// stamps of their index.
func FuzzRead(f *testing.F) {
	ts := stamps(1, 2, 3, 4, 5, 6)
	ints := telem.NewSeriesV[int64](1, 2, 3, 4, 5, 6).Data
	ss := strs("a", "bb", "", "ccc", "d", "ee")
	// Three index pointers whose time ranges start below their first stamps, and data
	// pointers that cross them.
	f.Add(
		encodePointers(
			old{0, 5, 1, 0, 16},
			old{5, 15, 1, 16, 16},
			old{15, 30, 1, 32, 16},
		),
		stamps(1, 2, 10, 11, 20, 21),
		encodePointers(old{0, 30, 1, 0, 48}),
		ints,
		encodePointers(old{0, 5, 1, 0, 11}, old{5, 30, 1, 11, 22}),
		ss,
	)
	// A repeat: the second index pointer holds the last stamps of the first again.
	f.Add(
		encodePointers(old{1, 4, 1, 0, 24}, old{2, 7, 1, 24, 40}),
		append(stamps(1, 2, 3), stamps(2, 3, 4, 5, 6)...),
		encodePointers(old{1, 4, 1, 0, 24}, old{2, 7, 1, 24, 40}),
		telem.NewSeriesV[int64](1, 2, 3, 2, 3, 4, 5, 6).Data,
		encodePointers(old{1, 7, 1, 0, uint32(len(ss))}),
		ss,
	)
	// Data pointers that overlap, and a pointer past its file.
	f.Add(
		encodePointers(old{1, 7, 1, 0, 48}, old{7, 9, 1, 48, 16}),
		ts,
		encodePointers(old{1, 4, 1, 0, 24}, old{1, 4, 1, 24, 24}, old{4, 9, 1, 24, 40}),
		ints,
		encodePointers(old{2, 6, 1, 3, 100}),
		ss,
	)
	addRecords(f)
	f.Fuzz(func(t *testing.T, ip, ib, dp, db, sp, sb []byte) {
		fs := fuzzRoot(t, [3][]byte{ip, dp, sp}, [3][]byte{ib, db, sb})
		p, err := convert.Read(convert.Config{
			FS:       fs,
			Codec:    codec,
			Pointers: fuzzPointers,
		})
		if err != nil {
			return
		}
		sizes := map[uint32]int{1: len(ib), 2: len(db), 3: len(sb)}
		checkSnapshot(t, p.Snapshot, sizes, ib)
		load(t, p.Snapshot)
	})
}
