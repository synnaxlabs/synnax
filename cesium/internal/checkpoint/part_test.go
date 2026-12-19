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
	"encoding/binary"
	"os"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/state"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// partFile is the file name of part 1.
const partFile = "0000000000000001.part"

// sealed returns a sealed segment of clock 5 with one pointer at stamp.
func sealed(id uint64, stamp telem.TimeStamp) state.Segment {
	return state.Segment{
		ID: id, Clock: 5, Version: 1, DataType: 7, Sealed: true, Length: 8,
		Pointers: state.NewPointers(state.Pointer{
			First: stamp, Last: stamp, Alignment: telem.NewAlignment(uint32(id), 0),
			Length: 8, Samples: 1,
		}),
	}
}

// withSealed returns a snapshot of key 5 that holds segs and one open segment.
func withSealed(segs ...state.Segment) *state.Snapshot {
	open := state.Segment{ID: 100, Clock: 5, Version: 1, DataType: 7}
	return &state.Snapshot{
		Sequence: 9,
		Limits:   state.Limits{Segments: 101, Alignments: 101},
		Channels: []*state.Channel{state.NewChannel(5, append(segs, open)...)},
	}
}

// sectionParts and sectionDead are the kinds of the part records and the dead bitmaps
// of a head.
const (
	sectionParts = 1
	sectionDead  = 2
)

var _ = Describe("Parts", func() {
	var (
		fs xfs.FS
		c  *checkpoint.Owner
	)
	BeforeEach(func() {
		fs = xfs.NewMem()
		c = MustSucceed(checkpoint.New(checkpoint.Config{
			FS:         fs,
			DB:         db,
			LogSize:    logSize,
			OnPrepared: func(uint64, error) {},
			OnFailed:   noFailure,
			Executor:   goExec,
			PartSize:   1,
		}))
		start(c)
	})
	// partFiles returns the names of the part files in the root, in order.
	partFiles := func() []string {
		GinkgoHelper()
		var names []string
		for _, e := range MustSucceed(fs.List("")) {
			if strings.HasSuffix(e.Name(), ".part") {
				names = append(names, e.Name())
			}
		}
		slices.Sort(names)
		return names
	}
	// switchTo writes the head of generation with a part size of one byte, so every
	// sealed segment that no part holds goes to a part, waits until the root holds the
	// part files of names alone, and returns the head.
	switchTo := func(
		generation uint64,
		s *state.Snapshot,
		names ...string,
	) checkpoint.Header {
		GinkgoHelper()
		c.Head(generation, s)
		Eventually(func() error { return readErr(fs, generation) }).Should(Succeed())
		Eventually(partFiles).Should(Equal(names))
		h, _ := MustSucceed2(checkpoint.Read(fs, generation))
		return h
	}
	// load reads the head of generation and adds the segments of its parts.
	load := func(generation uint64) *state.Snapshot {
		GinkgoHelper()
		h, s := MustSucceed2(checkpoint.Read(fs, generation))
		MustSucceed(checkpoint.LoadParts(fs, h, s))
		return s
	}
	// ids returns the identities of the segments of key 5 in s.
	ids := func(s *state.Snapshot) []uint64 {
		GinkgoHelper()
		Expect(s.Channels).To(HaveLen(1))
		var out []uint64
		for seg := range s.Channels[0].All() {
			out = append(out, seg.ID)
		}
		return out
	}
	// field returns the 64-bit field at offset off of part record i of the head of
	// generation.
	field := func(generation, i, off uint64) uint64 {
		GinkgoHelper()
		b := fileBytes(fs, checkpoint.Name(generation))
		return binary.LittleEndian.Uint64(b[at(b, sectionParts, i, off):])
	}

	It("Should move sealed segments past the part size to a part, and keep the rest "+
		"in the head", func() {
		switchTo(
			2,
			withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30)),
			partFile,
		)
		Expect(field(2, 0, 0)).To(Equal(uint64(1)))
		Expect(field(2, 0, 24)).To(Equal(uint64(10)))
		Expect(field(2, 0, 32)).To(Equal(uint64(30)))
		_, s := MustSucceed2(checkpoint.Read(fs, 2))
		Expect(s.Limits.Parts).To(Equal(uint64(2)))
		Expect(ids(s)).To(Equal([]uint64{100}))
		Expect(ids(load(2))).To(Equal([]uint64{1, 2, 3, 100}))
	})

	It("Should name the file of a part by its identity", func() {
		switchTo(2, withSealed(sealed(1, 10)), checkpoint.PartName(1))
		Expect(checkpoint.PartName(0x1a)).To(Equal("000000000000001a.part"))
	})

	It("Should give back the whole state from a head and its parts", func() {
		whole := withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30))
		switchTo(2, whole, partFile)
		Expect(load(2).Channels).To(Equal(whole.Channels))
	})

	It("Should hand the tags of the part segments that are not dead to OnParted when "+
		"it opens", func() {
		switchTo(
			2,
			withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30)),
			partFile,
		)
		switchTo(3, withSealed(sealed(1, 10), sealed(2, 20)), partFile)
		h, s := MustSucceed2(checkpoint.Read(fs, 3))
		var tags [][]state.Tag
		MustSucceed(checkpoint.New(checkpoint.Config{
			FS:         fs,
			DB:         db,
			LogSize:    logSize,
			OnPrepared: func(uint64, error) {},
			OnFailed:   noFailure,
			Executor:   goExec,
			Parts:      MustSucceed(checkpoint.LoadParts(fs, h, s)),
			OnParted: func(t []state.Tag, _ []uint64) {
				tags = append(tags, t)
			},
		}))
		Expect(tags).To(Equal([][]state.Tag{{
			{Part: 1, Segment: sealed(1, 10)},
			{Part: 1, Segment: sealed(2, 20)},
		}}))
	})

	It("Should hand no tags to OnParted when it opens with no parts", func() {
		var calls int
		MustSucceed(checkpoint.New(checkpoint.Config{
			FS:         fs,
			DB:         db,
			LogSize:    logSize,
			OnPrepared: func(uint64, error) {},
			OnFailed:   noFailure,
			Executor:   goExec,
			OnParted:   func([]state.Tag, []uint64) { calls++ },
		}))
		Expect(calls).To(BeZero())
	})

	It("Should keep the parts of a loaded head at the next switch of a new owner",
		func() {
			whole := withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30))
			switchTo(2, whole, partFile)
			h, s := MustSucceed2(checkpoint.Read(fs, 2))
			parts := MustSucceed(checkpoint.LoadParts(fs, h, s))
			c = MustSucceed(checkpoint.New(checkpoint.Config{
				FS:         fs,
				DB:         db,
				LogSize:    logSize,
				OnPrepared: func(uint64, error) {},
				OnFailed:   noFailure,
				Executor:   goExec,
				PartSize:   1,
				Parts:      parts,
				Live:       2,
			}))
			start(c)
			switchTo(3, s, partFile)
			Expect(field(3, 0, 0)).To(Equal(uint64(1)))
			Expect(load(3).Channels).To(Equal(whole.Channels))
		})

	It("Should set the bit of a dead part segment", func() {
		switchTo(
			2,
			withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30)),
			partFile,
		)
		switchTo(3, withSealed(sealed(1, 10), sealed(2, 20)), partFile)
		b := fileBytes(fs, checkpoint.Name(3))
		off, n := section(b, sectionDead)
		Expect(b[off : off+n]).To(Equal([]byte{0b100}))
		Expect(ids(load(3))).To(Equal([]uint64{1, 2, 100}))
	})

	It("Should write a part again under a new identity when half of it is dead",
		func() {
			switchTo(
				2,
				withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30)),
				partFile,
			)
			// The root keeps the part of the head before for readers.
			switchTo(3, withSealed(sealed(1, 10)), partFile, "0000000000000002.part")
			b := fileBytes(fs, checkpoint.Name(3))
			_, n := section(b, sectionDead)
			Expect(n).To(BeZero())
			Expect(ids(load(3))).To(Equal([]uint64{1, 100}))
			// The owner leaves part 1, which no live head names, to OnParted.
			switchTo(4, withSealed(sealed(1, 10)), partFile, "0000000000000002.part")
		})

	It("Should write a part again under a new identity when a segment in it is cut",
		func() {
			switchTo(
				2,
				withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30)),
				partFile,
			)
			cut := sealed(2, 20)
			cut.Pointers = state.Pointers{}
			switchTo(
				3,
				withSealed(sealed(1, 10), cut, sealed(3, 30)),
				partFile,
				"0000000000000002.part",
			)
			loaded := load(3)
			Expect(ids(loaded)).To(Equal([]uint64{1, 2, 3, 100}))
			segs := slices.Collect(loaded.Channels[0].All())
			Expect(segs[1].Pointers.Len()).To(BeZero())
		})

	It("Should write the part of a switch after a failed switch under a new identity",
		func() {
			fs = xfs.NewMem()
			failed := make(chan uint64, 1)
			c = MustSucceed(checkpoint.New(checkpoint.Config{
				FS:         fs,
				DB:         db,
				LogSize:    logSize,
				OnPrepared: func(uint64, error) {},
				OnFailed:   func(generation uint64, _ error) { failed <- generation },
				Executor:   goExec,
				PartSize:   1,
			}))
			start(c)
			// A file in place of head 2 fails the switch after it writes part 1.
			Expect(
				MustSucceed(fs.Open(checkpoint.Name(2), os.O_CREATE|os.O_RDWR)).Close(),
			).To(Succeed())
			c.Head(2, withSealed(sealed(1, 10)))
			Eventually(failed).Should(Receive(Equal(uint64(2))))
			Expect(partFiles()).To(BeEmpty())
			switchTo(3, withSealed(sealed(1, 10)), "0000000000000002.part")
		})

	// kept returns the identities of the segments of key 5 in s with a Kept mark.
	kept := func(s *state.Snapshot) set.Set[uint64] {
		GinkgoHelper()
		Expect(s.Channels).To(HaveLen(1))
		out := set.New[uint64]()
		for seg := range s.Channels[0].All() {
			if seg.Kept {
				out.Add(seg.ID)
			}
		}
		return out
	}

	It("Should keep the Kept mark of a segment record in a part", func() {
		one, three := sealed(1, 10), sealed(3, 30)
		one.Kept, three.Kept = true, true
		switchTo(2, withSealed(one, sealed(2, 20), three), partFile)
		Expect(kept(load(2))).To(Equal(set.New[uint64](1, 3)))
	})

	It("Should write a part again under a new identity when a segment in it gains "+
		"a Kept mark", func() {
		switchTo(2, withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30)), partFile)
		two := sealed(2, 20)
		two.Kept = true
		// The root keeps the part of the head before for readers.
		switchTo(
			3,
			withSealed(sealed(1, 10), two, sealed(3, 30)),
			partFile,
			"0000000000000002.part",
		)
		Expect(kept(load(3))).To(Equal(set.New[uint64](2)))
	})

	It("Should keep a candidate of a rewrite in the head at a switch", func() {
		s := withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30))
		s.Candidates = []uint64{2}
		switchTo(2, s, partFile)
		_, head := MustSucceed2(checkpoint.Read(fs, 2))
		Expect(ids(head)).To(Equal([]uint64{2, 100}))
		Expect(ids(load(2))).To(Equal([]uint64{1, 2, 3, 100}))
	})

	It("Should kill the part record of a segment that turns into a candidate, and "+
		"keep the segment in the head", func() {
		switchTo(
			2,
			withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30)),
			partFile,
		)
		s := withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30))
		s.Candidates = []uint64{2}
		switchTo(3, s, partFile)
		b := fileBytes(fs, checkpoint.Name(3))
		off, n := section(b, sectionDead)
		Expect(b[off : off+n]).To(Equal([]byte{0b010}))
		_, head := MustSucceed2(checkpoint.Read(fs, 3))
		Expect(ids(head)).To(Equal([]uint64{2, 100}))
		Expect(ids(load(3))).To(Equal([]uint64{1, 2, 3, 100}))
	})

	It("Should drop a part whose segments are all dead", func() {
		switchTo(2, withSealed(sealed(1, 10)), partFile)
		switchTo(3, withSealed(), partFile)
		Expect(ids(load(3))).To(Equal([]uint64{100}))
		switchTo(4, withSealed(), partFile)
	})

	It("Should refuse to load a part that the head names and the root lacks", func() {
		h := switchTo(2, withSealed(sealed(1, 10)), partFile)
		Expect(fs.Remove(partFile)).To(Succeed())
		_, s := MustSucceed2(checkpoint.Read(fs, 2))
		Expect(checkpoint.LoadParts(fs, h, s)).Error().To(And(
			MatchError(place.ErrCorrupt),
			MatchError(ContainSubstring("part 1 that head 2 names is missing")),
		))
	})

	It("Should refuse a part that is not the one that the head names", func() {
		switchTo(2, withSealed(sealed(1, 10)), partFile)
		b := fileBytes(fs, checkpoint.Name(2))
		crc := at(b, sectionParts, 0, 44)
		put32(b, crc, binary.LittleEndian.Uint32(b[crc:])+1)
		f := MustSucceed(fs.Open(checkpoint.Name(2), os.O_RDWR))
		MustSucceed(f.WriteAt(reseal(b), 0))
		Expect(f.Close()).To(Succeed())
		h, s := MustSucceed2(checkpoint.Read(fs, 2))
		Expect(checkpoint.LoadParts(fs, h, s)).Error().To(And(
			MatchError(place.ErrCorrupt),
			MatchError(ContainSubstring("not the part that its head names")),
		))
	})

	DescribeTable(
		"Should refuse a head whose part records or dead bitmaps break the format",
		func(later *state.Snapshot, mutate func(b []byte), msg string) {
			switchTo(
				2,
				withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30)),
				partFile,
			)
			c.Head(3, later)
			Eventually(func() error { return readErr(fs, 3) }).Should(Succeed())
			b := fileBytes(fs, checkpoint.Name(3))
			mutate(b)
			f := MustSucceed(fs.Open(checkpoint.Name(3), os.O_RDWR))
			MustSucceed(f.WriteAt(reseal(b), 0))
			Expect(f.Close()).To(Succeed())
			Expect(checkpoint.Read(fs, 3)).Error().To(And(
				MatchError(place.ErrCorrupt),
				MatchError(ContainSubstring(msg)),
			))
		},
		Entry(
			"parts out of order",
			withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30), sealed(4, 40)),
			func(b []byte) { put64(b, at(b, sectionParts, 1, 0), 1) },
			"part 1 is not above part 1",
		),
		Entry(
			"a dead bitmap that does not start at 0",
			withSealed(sealed(1, 10), sealed(2, 20)),
			func(b []byte) { put32(b, at(b, sectionParts, 0, 40), 1) },
			"part 1 has its dead bitmap at 1",
		),
	)
})

var _ = Describe("Part determinism", func() {
	It("Should write the same part bytes for the same state", func() {
		write := func() []byte {
			fs := xfs.NewMem()
			c := MustSucceed(checkpoint.New(checkpoint.Config{
				FS:         fs,
				DB:         db,
				LogSize:    logSize,
				OnPrepared: func(uint64, error) {},
				OnFailed:   noFailure,
				Executor:   goExec,
				PartSize:   1,
			}))
			start(c)
			c.Head(2, withSealed(sealed(1, 10), sealed(2, 20)))
			Eventually(func() error { return readErr(fs, 2) }).Should(Succeed())
			return fileBytes(fs, partFile)
		}
		Expect(write()).To(Equal(write()))
	})
})
