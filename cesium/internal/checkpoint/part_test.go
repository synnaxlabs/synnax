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
	"fmt"
	"os"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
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
// inPart returns records of c with each sealed segment tagged with the identity of
// part.
func inPart(part uint64, c *state.Channel) []state.Segment {
	segs := records(c)
	for i := range segs {
		if segs[i].Sealed {
			segs[i].Part = part
		}
	}
	return segs
}

func withSealed(segs ...state.Segment) *state.Snapshot {
	open := state.Segment{ID: 100, Clock: 5, Version: 1, DataType: 7}
	return &state.Snapshot{
		Sequence: 9,
		Limits:   state.Limits{Segments: 101, Alignments: 101},
		Channels: []*state.Channel{state.NewChannel(5, append(segs, open)...)},
	}
}

// withKills returns s with a kill of each segment of ids of key 5, logged in the log of
// generation.
func withKills(s *state.Snapshot, generation uint64, ids ...uint64) *state.Snapshot {
	for _, id := range ids {
		s.Kills = append(
			s.Kills,
			state.Kill{Key: 5, Segment: id, Generation: generation},
		)
	}
	return s
}

// sectionParts and sectionDead are the kinds of the part records and the dead bitmaps
// of a head.
const (
	sectionParts = 1
	sectionDead  = 2
)

// reopenState returns the first snapshot after the state opens with head and parts.
func reopenState(
	generation uint64,
	head *state.Snapshot,
	parts *checkpoint.Index,
) *state.Snapshot {
	GinkgoHelper()
	st := MustSucceed(state.Open(state.Config{
		Versions:   set.New[uint16](1),
		Version:    testutil.Version(1),
		Append:     func(*log.Entry) {},
		Executor:   goExec,
		OnHead:     func(uint64, *state.Snapshot) {},
		Generation: generation,
		Parts:      parts.Parts(),
	}, head))
	return st.EndReplay()
}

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
		loadParts(fs, h, s)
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
	// field returns the 64-bit field at offset off of the first part record of the head
	// of generation.
	field := func(generation, off uint64) uint64 {
		GinkgoHelper()
		b := fileBytes(fs, checkpoint.Name(generation))
		return binary.LittleEndian.Uint64(b[at(b, sectionParts, 0, off):])
	}

	It("Should move sealed segments past the part size to a part, and keep the rest "+
		"in the head", func() {
		switchTo(
			2,
			withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30)),
			partFile,
		)
		Expect(field(2, 0)).To(Equal(uint64(1)))
		Expect(field(2, 24)).To(Equal(uint64(10)))
		Expect(field(2, 32)).To(Equal(uint64(30)))
		_, s := MustSucceed2(checkpoint.Read(fs, 2))
		Expect(s.Limits.Parts).To(Equal(uint64(2)))
		Expect(ids(s)).To(Equal([]uint64{100}))
		Expect(ids(load(2))).To(Equal([]uint64{1, 2, 3, 100}))
	})

	DescribeTable("Should return the size of the sealed segment records that no part "+
		"holds, and whether it passes the part size", func(partSize int, oversized bool) {
		// The records of key 5 and its 3 sealed segments take 32 + 3 * (32 + 36) bytes.
		s := withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30))
		size, over := checkpoint.Oversized(s, partSize)
		Expect(size).To(Equal(236))
		Expect(over).To(Equal(oversized))
	},
		Entry("a part size below their size", 235, true),
		Entry("a part size of their size", 236, false),
		Entry("a part size of zero, which means 8 MiB", 0, false),
	)

	It("Should name the file of a part by its identity", func() {
		switchTo(2, withSealed(sealed(1, 10)), checkpoint.PartName(1))
		Expect(checkpoint.PartName(0x1a)).To(Equal("000000000000001a.part"))
	})

	It("Should give back the whole state from a head and its parts", func() {
		whole := withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30))
		switchTo(2, whole, partFile)
		loaded := load(2)
		Expect(loaded.Channels).To(HaveLen(1))
		Expect(records(loaded.Channels[0])).To(Equal(inPart(1, whole.Channels[0])))
		Expect(loaded.Channels[0].Oldest).To(Equal(uint64(1)))
		Expect(loaded.Channels[0].Newest).To(Equal(uint64(1)))
	})

	It(
		"Should apply the latest cut and ignore a drop before the key was reused",
		func() {
			switchTo(
				2,
				withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30)),
				partFile,
			)
			s := withKills(withSealed(sealed(2, 20), sealed(3, 30)), 2, 1)
			s.Kills = append(s.Kills, state.Kill{Key: 5, All: true, Generation: 1})
			switchTo(3, withKills(s, 1, 1), partFile)
			Expect(ids(load(3))).To(Equal([]uint64{2, 3, 100}))
		},
	)

	It("Should give each key the range of the parts that hold its live records, after "+
		"a switch that changes only a dead mark and one that changes nothing", func() {
		// snapshot returns a state of key 5 with the sealed segments fives and of key 6
		// with the sealed segments sixes, each key with one open segment.
		snapshot := func(fives, sixes []uint64, kills ...state.Kill) *state.Snapshot {
			segs := func(ids []uint64, open uint64) []state.Segment {
				out := make([]state.Segment, 0, len(ids)+1)
				for _, id := range ids {
					out = append(out, sealed(id, telem.TimeStamp(10*id)))
				}
				return append(
					out,
					state.Segment{ID: open, Clock: 5, Version: 1, DataType: 7},
				)
			}
			return &state.Snapshot{
				Sequence: 9,
				Limits:   state.Limits{Segments: 101, Alignments: 101},
				Channels: []*state.Channel{
					state.NewChannel(5, segs(fives, 100)...),
					state.NewChannel(6, segs(sixes, 99)...),
				},
				Kills: kills,
			}
		}
		// ranges returns the part range of each key that the head of generation names.
		ranges := func(generation uint64) map[uint32][2]uint64 {
			GinkgoHelper()
			_, s := MustSucceed2(checkpoint.Read(fs, generation))
			out := make(map[uint32][2]uint64)
			for _, ch := range s.Channels {
				if ch.Oldest != 0 {
					out[ch.Key] = [2]uint64{ch.Oldest, ch.Newest}
				}
			}
			return out
		}
		both := []string{partFile, checkpoint.PartName(2)}
		switchTo(2, snapshot([]uint64{1, 2}, []uint64{3}), partFile)
		Expect(ranges(2)).To(Equal(map[uint32][2]uint64{5: {1, 1}, 6: {1, 1}}))
		switchTo(3, snapshot([]uint64{1, 2, 4}, []uint64{3}), both...)
		Expect(ranges(3)).To(Equal(map[uint32][2]uint64{5: {1, 2}, 6: {1, 1}}))
		// The kill marks dead the only record of key 6, one of the three of part 1.
		kill := state.Kill{Key: 6, Segment: 3, Generation: 3}
		switchTo(4, snapshot([]uint64{1, 2, 4}, nil, kill), both...)
		Expect(ranges(4)).To(Equal(map[uint32][2]uint64{5: {1, 2}}))
		switchTo(5, snapshot([]uint64{1, 2, 4}, nil), both...)
		Expect(ranges(5)).To(Equal(map[uint32][2]uint64{5: {1, 2}}))
	})

	It("Should keep the parts of a loaded head at the next switch of a new owner",
		func() {
			whole := withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30))
			switchTo(2, whole, partFile)
			h, s := MustSucceed2(checkpoint.Read(fs, 2))
			parts := checkpoint.NewIndex(h, s)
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
			switchTo(3, reopenState(2, s, parts), partFile)
			Expect(field(3, 0)).To(Equal(uint64(1)))
			loaded := load(3)
			Expect(loaded.Channels).To(HaveLen(1))
			Expect(records(loaded.Channels[0])).To(Equal(inPart(1, whole.Channels[0])))
			Expect(loaded.Channels[0].Oldest).To(Equal(uint64(1)))
			Expect(loaded.Channels[0].Newest).To(Equal(uint64(1)))
		})

	It("Should set the bit of a dead part segment", func() {
		switchTo(
			2,
			withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30)),
			partFile,
		)
		switchTo(3, withKills(withSealed(sealed(1, 10), sealed(2, 20)), 2, 3), partFile)
		b := fileBytes(fs, checkpoint.Name(3))
		off, n := section(b, sectionDead)
		Expect(b[off : off+n]).To(Equal([]byte{0b100}))
		Expect(ids(load(3))).To(Equal([]uint64{1, 2, 100}))
	})

	It("Should keep in their part the segments that the state tags once it applied "+
		"the Parted of the switch that wrote them", func() {
		switchTo(2, withSealed(sealed(1, 10), sealed(2, 20)), partFile)
		one, two := sealed(1, 10), sealed(2, 20)
		one.Part, two.Part = 1, 1
		s := withSealed(one, two)
		s.Parted = 2
		switchTo(3, s, partFile)
		_, head := MustSucceed2(checkpoint.Read(fs, 3))
		Expect(ids(head)).To(Equal([]uint64{100}))
		Expect(ids(load(3))).To(Equal([]uint64{1, 2, 100}))
	})

	It("Should give the parts of a head with their dead marks in that head", func() {
		index := func(generation uint64) *checkpoint.Index {
			GinkgoHelper()
			h, s := MustSucceed2(checkpoint.Read(fs, generation))
			return checkpoint.NewIndex(h, s)
		}
		switchTo(
			2,
			withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30)),
			partFile,
		)
		// The clean after the switch to 3 removes head 2, since no log 2 exists.
		second := index(2)
		switchTo(3, withKills(withSealed(sealed(1, 10), sealed(2, 20)), 2, 3), partFile)
		Expect(second.Parts()).To(Equal([]state.Part{{ID: 1}}))
		Expect(index(3).Parts()).To(Equal([]state.Part{{ID: 1, Dead: []byte{0b100}}}))
	})

	It("Should give each key the size of its live part records in each head", func() {
		// size returns the parted size of key 5 in the head of generation, which the
		// live records of its parts must add up to.
		size := func(generation uint64) telem.Size {
			GinkgoHelper()
			h, s := MustSucceed2(checkpoint.Read(fs, generation))
			size := s.Channels[0].PartedSize
			held := s.Channels[0].Size() - size
			loadParts(fs, h, s)
			var sum telem.Size
			for seg := range s.Channels[0].All() {
				sum += seg.Pointers.Size()
			}
			Expect(sum - held).To(Equal(size))
			return size
		}
		five := []state.Segment{
			sealed(1, 10), sealed(2, 20), sealed(3, 30), sealed(4, 40), sealed(5, 50),
		}
		names := []string{
			partFile,
			checkpoint.PartName(2),
			checkpoint.PartName(3),
			checkpoint.PartName(4),
		}
		switchTo(2, withSealed(five...), names[:1]...)
		Expect(size(2)).To(Equal(telem.Size(40)))
		switchTo(3, withKills(withSealed(five[0]), 2, 2), names[:1]...)
		Expect(size(3)).To(Equal(telem.Size(32)))
		// The snapshot repeats a kill that the last head folded.
		switchTo(4, withKills(withSealed(five[0], sealed(6, 60)), 2, 2), names[:2]...)
		Expect(size(4)).To(Equal(telem.Size(40)))
		_, loaded := MustSucceed2(checkpoint.Read(fs, 4))
		Expect(loaded.Channels[0].Oldest).To(Equal(uint64(1)))
		Expect(loaded.Channels[0].Newest).To(Equal(uint64(2)))
		// The kills leave part 1 half dead, so its live records move to part 3.
		switchTo(5, withKills(withSealed(five[0]), 4, 3, 4), names[:3]...)
		Expect(size(5)).To(Equal(telem.Size(24)))
		drop := withSealed(sealed(7, 70))
		drop.Kills = []state.Kill{
			{Key: 5, Segment: 5, Generation: 5},
			{Key: 5, All: true, Generation: 5},
		}
		switchTo(6, drop, names...)
		Expect(size(6)).To(Equal(telem.Size(8)))
	})

	It("Should give each key a last stamp in parts that covers the state's and each "+
		"segment that the switch leaves to a part", func() {
		// last returns the last stamp in parts of key 5 in the head of generation.
		last := func(generation uint64) telem.TimeStamp {
			GinkgoHelper()
			_, s := MustSucceed2(checkpoint.Read(fs, generation))
			return s.Channels[0].PartedLast
		}
		// snapshot returns a snapshot of segs whose last stamp in parts is stamp.
		snapshot := func(stamp telem.TimeStamp, segs ...state.Segment) *state.Snapshot {
			s := withSealed(segs...)
			s.Channels[0].PartedLast = stamp
			return s
		}
		names := []string{partFile, checkpoint.PartName(2)}
		none := telem.TimeStampMin
		switchTo(2, snapshot(none, sealed(1, 20), sealed(2, 10)), names[:1]...)
		Expect(last(2)).To(Equal(telem.TimeStamp(20)))
		// The state has not taken the parts of head 2 yet.
		switchTo(3, snapshot(none, sealed(1, 20), sealed(2, 10)), names[:1]...)
		Expect(last(3)).To(Equal(telem.TimeStamp(20)))
		switchTo(4, snapshot(90, sealed(1, 20), sealed(2, 10)), names[:1]...)
		Expect(last(4)).To(Equal(telem.TimeStamp(90)))
		// A tombstone cut segment 1 and lowered the stamp of the state.
		cut := withKills(snapshot(15, sealed(2, 10)), 4, 1)
		switchTo(5, cut, names...)
		Expect(last(5)).To(Equal(telem.TimeStamp(15)))
	})

	It("Should give each key of a head its own last stamp in parts", func() {
		s := withSealed(sealed(1, 20))
		s.Channels = []*state.Channel{
			state.NewChannel(
				4,
				state.Segment{ID: 99, Clock: 4, Version: 1, DataType: 7},
			),
			s.Channels[0],
			state.NewChannel(6, sealed(2, 10)),
		}
		switchTo(2, s, partFile)
		_, read := MustSucceed2(checkpoint.Read(fs, 2))
		lasts := make(map[uint32]telem.TimeStamp)
		for _, ch := range read.Channels {
			lasts[ch.Key] = ch.PartedLast
		}
		Expect(lasts).To(Equal(map[uint32]telem.TimeStamp{
			4: telem.TimeStampMin,
			5: 20,
			6: 10,
		}))
	})

	It("Should keep the parted size of a key that is recreated after its drop when a "+
		"snapshot repeats the drop", func() {
		// snapshot holds sealed segments of key 5, and two of key 6 that keep part 1.
		snapshot := func(segs ...state.Segment) *state.Snapshot {
			s := withSealed(segs...)
			s.Channels = append(
				s.Channels,
				state.NewChannel(6, sealed(3, 30), sealed(4, 40)),
			)
			return s
		}
		size := func(generation uint64) telem.Size {
			GinkgoHelper()
			_, s := MustSucceed2(checkpoint.Read(fs, generation))
			return s.Channels[0].PartedSize
		}
		drop := []state.Kill{{Key: 5, All: true, Generation: 2}}
		names := []string{partFile, checkpoint.PartName(2), checkpoint.PartName(3)}
		switchTo(2, snapshot(sealed(1, 10)), names[:1]...)
		Expect(size(2)).To(Equal(telem.Size(8)))
		recreated := snapshot(sealed(7, 70))
		recreated.Kills = drop
		switchTo(3, recreated, names[:2]...)
		Expect(size(3)).To(Equal(telem.Size(8)))
		repeated := snapshot(sealed(7, 70), sealed(8, 80))
		repeated.Kills = drop
		switchTo(4, repeated, names...)
		Expect(size(4)).To(Equal(telem.Size(16)))
	})

	It("Should write a part again under a new identity when half of it is dead",
		func() {
			switchTo(
				2,
				withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30)),
				partFile,
			)
			switchTo(
				3,
				withKills(withSealed(sealed(1, 10)), 2, 2, 3),
				partFile,
				"0000000000000002.part",
			)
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
				withKills(withSealed(sealed(1, 10), cut, sealed(3, 30)), 2, 2),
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

	It("Should keep live a part record whose segment the state leaves out, until a "+
		"kill marks it dead", func() {
		switchTo(2, withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30)), partFile)
		switchTo(3, withSealed(sealed(1, 10), sealed(3, 30)), partFile)
		Expect(ids(load(3))).To(Equal([]uint64{1, 2, 3, 100}))
		switchTo(4, withKills(withSealed(sealed(1, 10), sealed(3, 30)), 3, 2), partFile)
		Expect(ids(load(4))).To(Equal([]uint64{1, 3, 100}))
	})

	It("Should write the record of a segment again in a new part when it gains its "+
		"checks", func() {
		old := func(id uint64, stamp telem.TimeStamp, checked bool) state.Segment {
			s := sealed(id, stamp)
			s.Version, s.Checked = 0, checked
			return s
		}
		switchTo(
			2,
			withSealed(old(1, 10, false), old(2, 20, false), old(3, 30, false)),
			partFile,
		)
		switchTo(
			3,
			withKills(
				withSealed(old(1, 10, false), old(2, 20, true), old(3, 30, false)),
				2,
				2,
			),
			partFile,
			"0000000000000002.part",
		)
		segs := slices.Collect(load(3).Channels[0].All())
		Expect(segs[1].Checked).To(BeTrue())
		Expect(segs[0].Checked).To(BeFalse())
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

	It("Should keep a candidate of a rewrite in the head at a switch", func() {
		s := withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30))
		s.Candidates = []uint64{2}
		switchTo(2, s, partFile)
		_, head := MustSucceed2(checkpoint.Read(fs, 2))
		Expect(ids(head)).To(Equal([]uint64{2, 100}))
		Expect(ids(load(2))).To(Equal([]uint64{1, 2, 3, 100}))
	})

	It("Should drop a part whose segments are all dead", func() {
		// A switch keeps an older head only with its log.
		Expect(log.Prepare(fs, 2, logSize)).To(Succeed())
		switchTo(2, withSealed(sealed(1, 10)), partFile)
		switchTo(3, withKills(withSealed(), 2, 1), partFile)
		Expect(ids(load(3))).To(Equal([]uint64{100}))
		// A recovery that falls back to the older head still loads the part.
		Expect(ids(load(2))).To(Equal([]uint64{1, 100}))
		switchTo(4, withSealed(), partFile)
	})

	It("Should name the parts of a head without a read of their files", func() {
		h := switchTo(2, withSealed(sealed(1, 10)), partFile)
		Expect(fs.Remove(partFile)).To(Succeed())
		_, s := MustSucceed2(checkpoint.Read(fs, 2))
		Expect(checkpoint.NewIndex(h, s).Parts()).To(Equal([]state.Part{{ID: 1}}))
	})

	It("Should refuse to read a part that the head names and the root lacks", func() {
		h := switchTo(2, withSealed(sealed(1, 10)), partFile)
		Expect(fs.Remove(partFile)).To(Succeed())
		_, s := MustSucceed2(checkpoint.Read(fs, 2))
		cache, x := readParts(fs, h, s)
		Expect(partRecords(cache, 5, x.Parts(), 1, 1, nil)).Error().To(And(
			MatchError(place.ErrCorrupt),
			MatchError(ContainSubstring("part 1 is missing")),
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
		cache, x := readParts(fs, h, s)
		Expect(partRecords(cache, 5, x.Parts(), 1, 1, nil)).Error().To(And(
			MatchError(place.ErrCorrupt),
			MatchError(ContainSubstring("not the part that its head names")),
		))
	})

	// expectRefusedIn writes a part of s, applies damage to its bytes, sets its
	// checksums again, and checks that a scan and a keyed read of key refuse it with an
	// error that holds msg.
	expectRefusedIn := func(
		s *state.Snapshot,
		damage func(b []byte),
		key uint32,
		msg string,
	) {
		GinkgoHelper()
		switchTo(2, s, partFile)
		b := fileBytes(fs, partFile)
		damage(b)
		Expect(xfs.WriteFile(fs, partFile, resealAs(b, place.Part))).To(Succeed())
		head := fileBytes(fs, checkpoint.Name(2))
		put32(
			head,
			at(head, sectionParts, 0, 44),
			binary.LittleEndian.Uint32(b[sectorCRC:]),
		)
		Expect(xfs.WriteFile(fs, checkpoint.Name(2), reseal(head))).To(Succeed())
		h, s := MustSucceed2(checkpoint.Read(fs, 2))
		faulty := fstestutil.WrapFaultyFS(fs)
		cache, x := readParts(faulty, h, s)
		refused := And(
			MatchError(checkpoint.ErrPartReadFailed),
			MatchError(place.ErrCorrupt),
			MatchError(ContainSubstring(msg)),
		)
		// partRecords scans the whole part.
		Expect(partRecords(cache, key, x.Parts(), 1, 1, nil)).Error().To(refused)
		Expect(cache.Reaching(
			&state.Preload{},
			&state.Channel{Key: key, Parts: x.Parts(), Oldest: 1, Newest: 1},
			telem.TimeStampMin,
			telem.TimeStampMax,
			false,
		)).Error().To(refused)
		Expect(faulty.OpenFiles()).To(BeZero())
	}

	// expectRefused is expectRefusedIn for a part of 500 keys with 10 segments each.
	expectRefused := func(damage func(b []byte), key uint32, msg string) {
		GinkgoHelper()
		expectRefusedIn(wide(500, 10), damage, key, msg)
	}

	It("Should refuse a part with segment records but no channel record", func() {
		expectRefused(func(b []byte) {
			// The segment section starts at the channel section, and takes its bytes.
			const entry, segmentSize = 24, 32
			l := layoutOf(b, 4)
			binary.LittleEndian.PutUint64(b[l.table+16:], 0)
			binary.LittleEndian.PutUint64(b[l.table+entry+8:], l.offs[0])
			binary.LittleEndian.PutUint64(
				b[l.table+entry+16:],
				(l.offs[2]-l.offs[0])/segmentSize,
			)
		}, 1, "but no channel record")
	})

	DescribeTable("Should refuse a part that passes its checksums, but where a key",
		func(record uint64, first uint32) {
			expectRefused(func(b []byte) {
				put32(b, layoutOf(b, 4).offs[0]+8*record+4, first)
			}, uint32(record+1), fmt.Sprintf(
				"channel record %d of part 1 is out of order", record,
			))
		},
		Entry("has no segment record", uint64(1), uint32(0)),
		Entry("has no segment record and is the last one", uint64(499), uint32(5000)),
		Entry("leaves out the first segment record", uint64(0), uint32(1)),
		Entry("starts after the last segment record", uint64(499), uint32(5001)),
	)

	DescribeTable("Should refuse a part that passes its checksums, but names",
		func(off uint64) {
			expectRefused(func(b []byte) {
				put64(b, off, binary.LittleEndian.Uint64(b[off:])+1)
			}, 1, "part 1 is not the part that its head names")
		},
		Entry("another database", uint64(16)),
		Entry("another switch", uint64(32)),
	)

	It("Should refuse a part whose clocks do not rise", func() {
		s := wide(500, 10)
		for i, ch := range s.Channels {
			segs := make([]state.Segment, 0, ch.Len())
			for seg := range ch.All() {
				seg.Clock = uint32(1000 + i%2)
				segs = append(segs, *seg)
			}
			s.Channels[i] = state.NewChannel(ch.Key, segs...)
		}
		expectRefusedIn(s, func(b []byte) {
			put32(b, layoutOf(b, 4).offs[3]+4, 1000)
		}, 1, "clock 1 of part 1 is out of order")
	})

	DescribeTable("Should refuse a part that passes its checksums, but where",
		func(record, field uint64, value uint32) {
			expectRefused(func(b []byte) {
				put32(b, layoutOf(b, 4).offs[1]+32*record+field, value)
			}, uint32(record/10+1), "of part 1 is out of order")
		},
		Entry("a key names a segment twice", uint64(1), uint64(0), uint32(1)),
		Entry("a key names a segment twice across two batches of a scan",
			uint64(4096), uint64(0), uint32(4096)),
		Entry("the pointers of a segment start before those of the segment before it",
			uint64(2), uint64(20), uint32(0)),
		Entry("the first pointer belongs to no segment",
			uint64(0), uint64(20), uint32(1)),
		Entry("the pointers of the last segment start after the last pointer",
			uint64(4999), uint64(20), uint32(5001)),
	)

	Describe("ReadPart", func() {
		It("Should read a part with no head", func() {
			switchTo(2, withSealed(sealed(1, 10), sealed(2, 20)), partFile)
			p := MustSucceed(checkpoint.ReadPart(fs, 1))
			Expect(p.DB).To(BeEquivalentTo(db))
			Expect(p.Switch).To(BeEquivalentTo(2))
			Expect(p.Channels()).To(HaveLen(1))
			Expect(p.Channels()[0].Key).To(BeEquivalentTo(5))
			Expect(
				ids(&state.Snapshot{Channels: p.Channels()}),
			).To(Equal([]uint64{1, 2}))
		})

		It("Should refuse a part that the root lacks", func() {
			Expect(checkpoint.ReadPart(fs, 1)).Error().To(MatchError(os.ErrNotExist))
		})

		DescribeTable(
			"Should refuse a part that fails a check",
			func(id uint64, mutate func(b []byte), msg string) {
				switchTo(2, withSealed(sealed(1, 10)), partFile)
				b := fileBytes(fs, partFile)
				mutate(b)
				name := fmt.Sprintf("%016x.part", id)
				f := MustSucceed(fs.Open(name, os.O_RDWR|os.O_CREATE))
				MustSucceed(f.WriteAt(b, 0))
				Expect(f.Close()).To(Succeed())
				faulty := fstestutil.WrapFaultyFS(fs)
				Expect(checkpoint.ReadPart(faulty, id)).Error().To(And(
					MatchError(place.ErrCorrupt),
					MatchError(ContainSubstring(msg)),
				))
				Expect(faulty.OpenFiles()).To(BeZero())
			},
			Entry("a zero header sector", uint64(1), func(b []byte) { clear(b[:512]) },
				"header sector fails its check"),
			Entry("a header sector whose checksum fails", uint64(1),
				func(b []byte) { b[40]++ }, "header sector fails its check"),
			Entry("a chunk whose checksum fails", uint64(1),
				func(b []byte) { b[bodyStart]++ }, "chunk at 4096 fails its check"),
			Entry("the sector of another part", uint64(2), func([]byte) {},
				"header sector fails its check"),
		)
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
			withKills(withSealed(sealed(1, 10), sealed(2, 20)), 2, 3),
			func(b []byte) { put32(b, at(b, sectionParts, 0, 40), 1) },
			"part 1 has its dead bitmap at 1",
		),
	)
})

var _ = Describe("Part determinism", func() {
	It("Should write the same part bytes for the same state", func() {
		write := func() []byte {
			GinkgoHelper()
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
