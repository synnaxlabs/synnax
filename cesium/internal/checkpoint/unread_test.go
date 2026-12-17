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
	"slices"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/state"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Faults that a switch goes on from", func() {
	var (
		fs       *opFS
		c        *checkpoint.Owner
		partSize int
		mu       sync.Mutex
		failed   []error
		tags     []state.Tag
		carried  [][]state.Kill
	)
	BeforeEach(func() { partSize = 1 })
	JustBeforeEach(func() {
		fs = newOpFS(xfs.NewMem())
		failed, tags, carried = nil, nil, nil
		c = MustSucceed(checkpoint.New(checkpoint.Config{
			FS:         fs,
			DB:         db,
			LogSize:    logSize,
			OnPrepared: func(uint64, error) {},
			OnFailed: func(_ uint64, err error) {
				mu.Lock()
				defer mu.Unlock()
				failed = append(failed, err)
			},
			Executor: goExec,
			PartSize: partSize,
			OnParted: func(
				_ uint64,
				t []state.Tag,
				_ []state.PartRange,
				_ []state.Part,
				k []state.Kill,
				_ []uint64,
			) {
				mu.Lock()
				defer mu.Unlock()
				tags, carried = append(tags, t...), append(carried, k)
			},
		}))
		start(c)
	})
	failures := func() []error {
		mu.Lock()
		defer mu.Unlock()
		return append([]error(nil), failed...)
	}
	tagged := func() []state.Tag {
		mu.Lock()
		defer mu.Unlock()
		return append([]state.Tag(nil), tags...)
	}
	kept := func() [][]state.Kill {
		mu.Lock()
		defer mu.Unlock()
		return append([][]state.Kill(nil), carried...)
	}
	failReads := func(name string) {
		fs.mu.Lock()
		defer fs.mu.Unlock()
		fs.failRead = name
	}
	// commit writes the head of generation from s, and returns what the head holds.
	commit := func(
		generation uint64,
		s *state.Snapshot,
	) (checkpoint.Header, *state.Snapshot) {
		GinkgoHelper()
		c.Head(generation, s)
		Eventually(func() error { return readErr(fs, generation) }).Should(Succeed())
		Eventually(kept).Should(HaveLen(int(generation) - 1))
		return MustSucceed2(checkpoint.Read(fs, generation))
	}
	// live returns the identities of the segments of key in the state of a head and its
	// parts.
	live := func(h checkpoint.Header, s *state.Snapshot, key uint32) []uint64 {
		GinkgoHelper()
		MustSucceed(checkpoint.LoadParts(fs, h, s))
		var ids []uint64
		for _, ch := range s.Channels {
			if ch.Key != key {
				continue
			}
			for seg := range ch.All() {
				ids = append(ids, seg.ID)
			}
		}
		return ids
	}
	// parts returns the parts of the head of generation with their dead marks.
	parts := func(generation uint64) []state.Part {
		GinkgoHelper()
		h, s := MustSucceed2(checkpoint.Read(fs, generation))
		return MustSucceed(checkpoint.LoadParts(fs, h, s)).Parts()
	}
	isPartError := SatisfyAll(
		MatchError(checkpoint.ErrPartReadFailed),
		MatchError(errRead),
		MatchError(ContainSubstring("part 1")),
	)

	It("Should keep the kills of a part in the head while a switch cannot read it, "+
		"and fold them at the first switch that can", func() {
		four := func() *state.Snapshot {
			return withSealed(sealed(1, 10), sealed(3, 30), sealed(4, 40))
		}
		commit(
			2,
			withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30), sealed(4, 40)),
		)
		kill := state.Kill{Key: 5, Segment: 2, Generation: 2}
		failReads(partFile)
		h, s := commit(3, withKills(four(), 2, 2))
		Eventually(failures).Should(ConsistOf(isPartError))
		Expect(s.Kills).To(Equal([]state.Kill{kill}))
		Expect(kept()[1]).To(Equal([]state.Kill{kill}))
		failReads("")
		// The head counts the record until a switch folds its kill.
		Expect(s.Channels[0].PartedSize).To(Equal(telem.Size(32)))
		Expect(parts(3)).To(Equal([]state.Part{{ID: 1}}))
		Expect(live(h, s, 5)).To(Equal([]uint64{1, 3, 4, 100}))
		h, s = commit(4, withKills(four(), 2, 2))
		Eventually(failures).Should(HaveLen(1))
		Expect(s.Kills).To(BeEmpty())
		Expect(kept()[2]).To(BeEmpty())
		Expect(s.Channels[0].PartedSize).To(Equal(telem.Size(24)))
		Expect(parts(4)).To(Equal([]state.Part{{ID: 1, Dead: []byte{0b10}}}))
		Expect(live(h, s, 5)).To(Equal([]uint64{1, 3, 4, 100}))
	})

	It("Should keep the rest of a segment that a delete cut after the snapshot of the "+
		"last head, while switches cannot read its part", func() {
		commit(
			2,
			withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30), sealed(4, 40)),
		)
		rest := sealed(2, 21)
		cut := func() *state.Snapshot {
			return withKills(
				withSealed(sealed(1, 10), rest, sealed(3, 30), sealed(4, 40)),
				2,
				2,
			)
		}
		failReads(partFile)
		commit(3, cut())
		Eventually(failures).Should(ConsistOf(isPartError))
		// The part of switch 3 holds the rest, so switch 4 does not write it again.
		h, s := commit(4, cut())
		Eventually(failures).Should(ConsistOf(isPartError, isPartError))
		failReads("")
		Expect(live(h, s, 5)).To(Equal([]uint64{1, 2, 3, 4, 100}))
		Expect(slices.Collect(s.Channels[0].All())).
			To(ContainElement(HaveValue(Equal(rest))))
	})

	It("Should recover the kills that a head keeps when the state opens", func() {
		commit(
			2,
			withSealed(sealed(1, 10), sealed(2, 20), sealed(3, 30), sealed(4, 40)),
		)
		failReads(partFile)
		h, s := commit(
			3,
			withKills(withSealed(sealed(1, 10), sealed(3, 30), sealed(4, 40)), 2, 2),
		)
		failReads("")
		parts := MustSucceed(checkpoint.LoadParts(fs, h, s))
		got := reopenState(3, s, parts).Kills
		Expect(got).To(Equal([]state.Kill{{Key: 5, Segment: 2, Generation: 2}}))
	})

	It("Should keep a half dead part that it cannot read for its rewrite, with the "+
		"dead marks of the switch", func() {
		two := func() *state.Snapshot {
			s := withSealed(sealed(1, 10), sealed(2, 20))
			s.Channels = append(
				s.Channels,
				state.NewChannel(6, sealed(3, 30), sealed(4, 40)),
			)
			return s
		}
		commit(2, two())
		failReads(partFile)
		s := withSealed(sealed(1, 10), sealed(2, 20))
		s.Kills = []state.Kill{{Key: 6, All: true, Generation: 2}}
		_, read := commit(3, s)
		Eventually(failures).Should(ConsistOf(isPartError))
		Expect(read.Kills).To(BeEmpty())
		failReads("")
		Expect(parts(3)).To(Equal([]state.Part{{ID: 1, Dead: []byte{0b1100}}}))
	})

	It("Should keep the kills that it carries in the order of the state", func() {
		both := func(five, six []state.Segment) *state.Snapshot {
			s := withSealed(five...)
			s.Channels = append(s.Channels, state.NewChannel(6, six...))
			return s
		}
		commit(2, both(
			[]state.Segment{sealed(1, 10), sealed(2, 20)},
			[]state.Segment{sealed(3, 30), sealed(4, 40)},
		))
		failReads(partFile)
		s := both([]state.Segment{sealed(1, 10)}, []state.Segment{sealed(4, 40)})
		s.Kills = []state.Kill{
			{Key: 6, Segment: 3, Generation: 2},
			{Key: 5, Segment: 2, Generation: 2},
		}
		_, read := commit(3, s)
		Expect(read.Kills).To(Equal(s.Kills))
	})

	Context("With records below the part size", func() {
		BeforeEach(func() { partSize = 1 << 20 })

		It("Should write a segment that the state tags with a part that the last "+
			"head does not name to a new part, and report one error", func() {
			bad := sealed(3, 30)
			bad.Part = 9
			h, s := commit(2, withSealed(sealed(1, 10), bad, sealed(4, 40)))
			Eventually(failures).Should(ConsistOf(SatisfyAll(
				Not(beMarked(checkpoint.ErrWriteFailed)),
				MatchError(ContainSubstring("segment 3 of key 5 with part 9")),
			)))
			Expect(tagged()).To(ContainElement(state.Tag{Part: 1, Segment: bad}))
			Expect(parts(2)).To(Equal([]state.Part{{ID: 1}}))
			Expect(live(h, s, 5)).To(Equal([]uint64{1, 3, 4, 100}))
			bad.Part = 1
			h, s = commit(3, withSealed(bad))
			Eventually(failures).Should(HaveLen(1))
			Expect(live(h, s, 5)).To(Equal([]uint64{1, 3, 4, 100}))
		})
	})
})
