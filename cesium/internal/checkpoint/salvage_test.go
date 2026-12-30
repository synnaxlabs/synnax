// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package checkpoint_test

import (
	"bytes"
	"encoding/binary"
	"math"
	"slices"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/state"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

const (
	// tableCopy is the offset in the header sector of the copy of the section table,
	// and sectorCRC that of the checksum of the sector.
	tableCopy = 100
	sectorCRC = 508
)

// fileLayout is where the tables and sections of a checkpoint file are.
type fileLayout struct {
	length, table, chunks uint64
	// offs holds the offset of each section, in file order.
	offs []uint64
}

func layoutOf(b []byte, sections int) fileLayout {
	l := fileLayout{
		length: uint64(len(b)),
		table:  binary.LittleEndian.Uint64(b[72:]),
		chunks: binary.LittleEndian.Uint64(b[88:]),
	}
	for i := range sections {
		l.offs = append(l.offs, binary.LittleEndian.Uint64(b[l.table+uint64(i)*24+8:]))
	}
	return l
}

// chunkOf returns the chunk that holds file offset off.
func chunkOf(off uint64) uint64 { return (off - bodyStart) / chunkSize }

// writeAt writes p at off of the file name in fs.
func writeAt(fs xfs.FS, name string, p []byte, off int64) {
	GinkgoHelper()
	b := fileBytes(fs, name)
	copy(b[off:], p)
	Expect(xfs.WriteFile(fs, name, b)).To(Succeed())
}

var _ = Describe("Salvage", func() {
	var (
		files *fstestutil.FaultyFS
		fs    *opFS
		c     *checkpoint.Owner
		mu    sync.Mutex
		heads map[uint64][]state.Part
	)
	BeforeEach(func() {
		files = fstestutil.WrapFaultyFS(xfs.NewMem())
		fs, heads = newOpFS(files), map[uint64][]state.Part{}
		c = MustSucceed(checkpoint.New(checkpoint.Config{
			FS:         fs,
			DB:         db,
			LogSize:    logSize,
			OnPrepared: func(uint64, error) {},
			OnFailed:   func(uint64, error) {},
			Executor:   goExec,
			PartSize:   1,
			OnParted: func(
				generation uint64,
				_ []state.Tag,
				_ []state.PartRange,
				parts []state.Part,
				_ []state.Kill,
				_ []uint64,
			) {
				mu.Lock()
				defer mu.Unlock()
				heads[generation] = parts
			},
		}))
		start(c)
	})

	// parted switches to a head of s, whose records go to one part, and returns the
	// part and the name of its file.
	parted := func(s *state.Snapshot) (state.Part, string) {
		GinkgoHelper()
		c.Head(2, s)
		Eventually(func() error { return readErr(fs, 2) }).Should(Succeed())
		var parts []state.Part
		Eventually(func() int {
			mu.Lock()
			defer mu.Unlock()
			parts = heads[2]
			return len(parts)
		}).Should(Equal(1))
		return parts[0], checkpoint.PartName(parts[0].ID)
	}
	type record struct {
		key uint32
		id  uint64
	}
	// keysOf returns the key of each segment of s.
	keysOf := func(s *state.Snapshot) map[uint64]uint32 {
		out := make(map[uint64]uint32)
		for _, ch := range s.Channels {
			for seg := range ch.All() {
				out[seg.ID] = ch.Key
			}
		}
		return out
	}
	// salvageLost returns the records that Salvage yields for hp, with every key
	// alive, and the key of each segment from keys, and the records that it loses.
	salvageLost := func(
		hp state.Part,
		keys map[uint64]uint32,
	) ([]record, checkpoint.Lost) {
		GinkgoHelper()
		var out []record
		lost := MustSucceed(c.Cache().Salvage(
			hp,
			checkpoint.PartName(hp.ID),
			func(uint32) ([]state.Kill, bool) { return nil, true },
			func(id uint64) (uint32, bool) {
				k, ok := keys[id]
				return k, ok
			},
			func(key uint32, seg state.Segment) { out = append(out, record{key, seg.ID}) },
		),
		)
		Eventually(files.OpenFiles).Should(BeZero())
		return out, lost
	}
	salvage := func(hp state.Part, keys map[uint64]uint32) []record {
		GinkgoHelper()
		out, _ := salvageLost(hp, keys)
		return out
	}
	// expect returns the records of s, a snapshot whose segments each hold one
	// pointer, that read when the chunks bad fail: a record reads when no bad chunk
	// holds its bytes, the bytes of the record after it, or those of its pointer.
	expect := func(s *state.Snapshot, l fileLayout, bad ...uint64) []record {
		touches := func(lo, hi uint64) bool {
			for _, b := range bad {
				if chunkOf(lo) <= b && b <= chunkOf(hi-1) {
					return true
				}
			}
			return false
		}
		var all []record
		for _, ch := range s.Channels {
			for seg := range ch.All() {
				all = append(all, record{ch.Key, seg.ID})
			}
		}
		var out []record
		segs, ptrs := l.offs[1], l.offs[2]
		for j, r := range all {
			at := segs + 32*uint64(j)
			hi := at + 32
			if j+1 < len(all) {
				hi += 32
			}
			p := ptrs + 36*uint64(j)
			if !touches(at, hi) && !touches(p, p+36) {
				out = append(out, r)
			}
		}
		return out
	}

	It("Should write a copy of both tables at the front of a head and a part", func() {
		_, name := parted(wide(300, 10))
		for _, file := range []struct {
			name     string
			sections int
		}{{name, 4}, {checkpoint.Name(2), 9}} {
			b := fileBytes(fs, file.name)
			l := layoutOf(b, file.sections)
			Expect(
				b[tableCopy : tableCopy+l.chunks-l.table],
			).To(Equal(b[l.table:l.chunks]))
			sums := min(l.length-l.chunks, bodyStart-sectorSize)
			Expect(
				b[sectorSize : sectorSize+sums],
			).To(Equal(b[l.chunks : l.chunks+sums]))
		}
	})

	DescribeTable("Should yield each record that reads in a damaged part", func(
		damage func(name string, l fileLayout),
		bad func(l fileLayout) []uint64,
	) {
		s := wide(300, 10)
		hp, name := parted(s)
		l := layoutOf(fileBytes(fs, name), 4)
		Expect(chunkOf(l.chunks - 1)).To(BeNumerically(">=", 3))
		damage(name, l)
		read, lost := salvageLost(hp, keysOf(s))
		if bad == nil {
			Expect(read).To(BeEmpty())
			Expect(
				lost,
			).To(Equal(checkpoint.Lost{Keys: map[uint32]int{}, Unnamed: true}))
			return
		}
		want := expect(s, l, bad(l)...)
		Expect(read).To(Equal(want))
		// The channel records of the 300 keys lie in chunk 0.
		named := !slices.Contains(bad(l), 0)
		keys := map[uint32]int{}
		if named {
			for _, ch := range s.Channels {
				keys[ch.Key] = ch.Len()
			}
			for _, r := range want {
				if keys[r.key]--; keys[r.key] == 0 {
					delete(keys, r.key)
				}
			}
		}
		Expect(lost).To(Equal(checkpoint.Lost{
			Keys:    keys,
			Unnamed: !named && len(want) < 3000,
		}))
	},
		Entry("a flip in each chunk of the body", func(name string, l fileLayout) {
			for i := uint64(0); i <= chunkOf(l.chunks-1); i++ {
				flip(fs, name, int64(bodyStart+i*chunkSize+100))
			}
		}, func(l fileLayout) []uint64 {
			var out []uint64
			for i := uint64(0); i <= chunkOf(l.chunks-1); i++ {
				out = append(out, i)
			}
			return out
		}),
		Entry("a flip in chunk 1", func(name string, _ fileLayout) {
			flip(fs, name, bodyStart+chunkSize+100)
		}, func(fileLayout) []uint64 { return []uint64{1} }),
		Entry("zeros over the header sector", func(name string, _ fileLayout) {
			writeAt(fs, name, make([]byte, sectorSize), 0)
		}, func(fileLayout) []uint64 { return nil }),
		Entry("zeros over the first 4 KiB", func(name string, _ fileLayout) {
			writeAt(fs, name, make([]byte, bodyStart), 0)
		}, func(fileLayout) []uint64 { return nil }),
		Entry("zeros over both tables", func(name string, l fileLayout) {
			writeAt(fs, name, make([]byte, l.length-l.table), int64(l.table))
		}, func(fileLayout) []uint64 { return nil }),
		Entry("zeros over the last 4 KiB", func(name string, l fileLayout) {
			writeAt(fs, name, make([]byte, 4096), int64(l.length-4096))
		}, func(l fileLayout) []uint64 {
			var out []uint64
			for i := chunkOf(l.length - 4096); i <= chunkOf(l.chunks-1); i++ {
				out = append(out, i)
			}
			return out
		}),
		Entry("a read error on chunk 1", func(name string, _ fileLayout) {
			at := int64(bodyStart + chunkSize)
			fs.onRead = func(file string, off int64, n int, err error) error {
				if file == name && off <= at && at < off+int64(n) {
					return errRead
				}
				return err
			}
		}, func(fileLayout) []uint64 { return []uint64{1} }),
		Entry("zeros over the last 4 KiB and a flip in the copy of the section table",
			func(name string, l fileLayout) {
				writeAt(fs, name, make([]byte, 4096), int64(l.length-4096))
				flip(fs, name, tableCopy+10)
			}, nil),
	)

	Describe("A part with no copy of its tables", func() {
		// uncopied writes zeros over the copies of the part name, as the build before
		// the copies wrote it, with the checksum of its header sector over the zeros in
		// the part and in its record in head 2. The cache then loads head 2 again.
		uncopied := func(name string) {
			GinkgoHelper()
			b := fileBytes(fs, name)
			clear(b[tableCopy:sectorCRC])
			clear(b[sectorSize:bodyStart])
			id := binary.LittleEndian.Uint64(b[24:])
			sum := place.Part(db, id, 0, 1).Sum(b[:sectorCRC])
			binary.LittleEndian.PutUint32(b[sectorCRC:], sum)
			Expect(xfs.WriteFile(fs, name, b)).To(Succeed())
			MustSucceed(checkpoint.ReadPart(fs, id))
			head := fileBytes(fs, checkpoint.Name(2))
			off, count := section(head, 1)
			Expect(count).To(Equal(uint64(1)))
			binary.LittleEndian.PutUint32(head[off+44:], sum)
			Expect(xfs.WriteFile(fs, checkpoint.Name(2), reseal(head))).To(Succeed())
			h, loaded := MustSucceed2(checkpoint.Read(fs, 2))
			c = MustSucceed(checkpoint.New(checkpoint.Config{
				FS:         fs,
				DB:         db,
				LogSize:    logSize,
				OnPrepared: func(uint64, error) {},
				OnFailed:   func(uint64, error) {},
				Executor:   goExec,
				PartSize:   1,
				Parts:      checkpoint.NewIndex(h, loaded),
				Live:       2,
			}))
			start(c)
		}

		It("Should salvage it from the tables at its end", func() {
			s := wide(300, 10)
			hp, name := parted(s)
			uncopied(name)
			l := layoutOf(fileBytes(fs, name), 4)
			flip(fs, name, bodyStart+chunkSize+100)
			Expect(salvage(hp, keysOf(s))).To(Equal(expect(s, l, 1)))
		})

		It("Should yield no record when its tables are gone", func() {
			s := wide(300, 10)
			hp, name := parted(s)
			uncopied(name)
			l := layoutOf(fileBytes(fs, name), 4)
			writeAt(fs, name, make([]byte, l.length-l.table), int64(l.table))
			Expect(salvage(hp, keysOf(s))).To(BeEmpty())
		})
	})

	Describe("A bad chunk of channel records", func() {
		// The channel records of 9,000 keys fill chunk 0, so a flip there takes the
		// key of each of its first 8,192 segments.
		It("Should take the key of a segment from keyOf, and lose the segment when "+
			"keyOf knows none or kills refuses the key", func() {
			s := wide(9000, 1)
			hp, name := parted(s)
			l := layoutOf(fileBytes(fs, name), 4)
			Expect(chunkOf(l.offs[1])).To(Equal(uint64(1)))
			flip(fs, name, bodyStart+8)
			keys := keysOf(s)
			Expect(salvage(hp, keys)).To(HaveLen(9000))
			Expect(salvage(hp, nil)).To(HaveLen(9000 - 8192))
			var odd []record
			MustSucceed(c.Cache().Salvage(
				hp,
				checkpoint.PartName(hp.ID),
				func(key uint32) ([]state.Kill, bool) { return nil, key%2 == 1 },
				func(id uint64) (uint32, bool) { return keys[id], true },
				func(key uint32, seg state.Segment) { odd = append(odd, record{key, seg.ID}) },
			),
			)
			Expect(odd).To(HaveLen(4500))
			Expect(odd).To(HaveEach(WithTransform(
				func(r record) uint32 { return r.key % 2 },
				Equal(uint32(1)),
			)))
		})
	})

	It(
		"Should yield no record of a missing part, and lose records with no key",
		func() {
			s := wide(3, 3)
			hp, name := parted(s)
			Expect(fs.Remove(name)).To(Succeed())
			read, lost := salvageLost(hp, keysOf(s))
			Expect(read).To(BeEmpty())
			Expect(
				lost,
			).To(Equal(checkpoint.Lost{Keys: map[uint32]int{}, Unnamed: true}))
		},
	)

	It("Should leave out a dead marked record after records that do not read", func() {
		s := wide(300, 10)
		hp, name := parted(s)
		flip(fs, name, bodyStart+chunkSize+100)
		read := salvage(hp, keysOf(s))
		last := read[len(read)-1]
		Expect(last.id).To(BeNumerically(">", len(read)))
		hp.Dead = make([]byte, 3000/8)
		hp.Dead[(last.id-1)/8] = 1 << ((last.id - 1) % 8)
		Expect(salvage(hp, keysOf(s))).To(Equal(read[:len(read)-1]))
	})

	It("Should not count a lost record that is dead marked or whose key kills refuses",
		func() {
			s := wide(300, 10)
			hp, name := parted(s)
			flip(fs, name, bodyStart+chunkSize+100)
			_, lost := salvageLost(hp, keysOf(s))
			Expect(lost.Keys).ToNot(BeEmpty())
			hp.Dead = bytes.Repeat([]byte{0xFF}, 3000/8+1)
			_, lost = salvageLost(hp, keysOf(s))
			Expect(lost).To(Equal(checkpoint.Lost{Keys: map[uint32]int{}}))
			hp.Dead = nil
			lost = MustSucceed(c.Cache().Salvage(
				hp,
				checkpoint.PartName(hp.ID),
				func(uint32) ([]state.Kill, bool) { return nil, false },
				func(uint64) (uint32, bool) { return 0, false },
				func(uint32, state.Segment) {},
			))
			Expect(lost).To(Equal(checkpoint.Lost{Keys: map[uint32]int{}}))
		})

	DescribeTable("Should not count a lost record that a delete or a drop covers",
		func(chunk uint64, cut func(l fileLayout, all []record) map[uint32]int) {
			s := wide(300, 10)
			hp, name := parted(s)
			l := layoutOf(fileBytes(fs, name), 4)
			flip(fs, name, int64(bodyStart+chunk*chunkSize+100))
			var all []record
			for _, ch := range s.Channels {
				for seg := range ch.All() {
					all = append(all, record{ch.Key, seg.ID})
				}
			}
			// kill returns kills of every segment of each key, or a drop of each key,
			// at a generation after the part.
			kill := func(drop bool) func(uint32) ([]state.Kill, bool) {
				return func(key uint32) ([]state.Kill, bool) {
					if drop {
						return []state.Kill{
							{Key: key, All: true, Generation: math.MaxUint64},
						}, true
					}
					var ks []state.Kill
					for _, r := range all {
						if r.key == key {
							ks = append(ks, state.Kill{
								Key: key, Segment: r.id, Generation: math.MaxUint64,
							})
						}
					}
					return ks, true
				}
			}
			for _, drop := range []bool{false, true} {
				lost := MustSucceed(c.Cache().Salvage(
					hp,
					name,
					kill(drop),
					func(uint64) (uint32, bool) { return 0, false },
					func(uint32, state.Segment) {},
				))
				want := map[uint32]int{}
				if !drop {
					want = cut(l, all)
				}
				Expect(lost).To(Equal(checkpoint.Lost{Keys: want}))
			}
		},
		Entry("a flip in a chunk of pointer records only", uint64(2),
			func(fileLayout, []record) map[uint32]int { return map[uint32]int{} }),
		Entry("a flip in a chunk of segment records", uint64(1),
			// A record whose segment record is in chunk 1 has no identity, so only a
			// drop covers it.
			func(l fileLayout, all []record) map[uint32]int {
				out := map[uint32]int{}
				for j, r := range all {
					at := l.offs[1] + 32*uint64(j)
					if chunkOf(at+31) == 1 || chunkOf(at) == 1 {
						out[r.key]++
					}
				}
				return out
			}),
	)
})
