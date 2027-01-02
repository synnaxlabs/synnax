// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package state_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/set"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("An open segment that a delete leaves with dead bytes", func() {
	var (
		a *appended
		s *state.State
		// asked counts the calls of OnReclaimable.
		asked int
	)
	// Segment 3 of key 6 holds samples at each stamp from 10 to 19, and segment 2 of
	// key 7 holds one at 10. Both are open, and a rewrite must free over 20 %.
	BeforeEach(func() {
		a, asked = &appended{}, 0
		h := head(20, 10)
		h.Channels = []*state.Channel{
			state.NewChannel(6, state.Segment{
				ID: 3, Clock: 5, Version: 1, DataType: 4, Length: 40, TailCRC: 9,
				Pointers: state.NewPointers(pointer(1, 0, 10, 19, 0, 40, 10)),
			}),
			state.NewChannel(7, state.Segment{
				ID: 2, Clock: 5, Version: 1, DataType: 4, Length: 4, TailCRC: 8,
				Pointers: state.NewPointers(pointer(1, 0, 10, 10, 0, 4, 1)),
			}),
		}
		s = MustSucceed(state.Open(rewriting(a), h))
		a.s, a.seq = s, h.Sequence
		run(s)
	})
	open := func(ctx context.Context) *state.Writer {
		GinkgoHelper()
		cfg := clockWriter(20, false, 5, 6, 7)
		cfg.OnReclaimable = func() { asked++ }
		return MustSucceed(s.OpenWriter(ctx, cfg))
	}
	// cut deletes the samples of key 6 from start on, up to before 19, or all of them
	// from 10 on.
	cut := func(start int64) {
		GinkgoHelper()
		t := &log.Tombstone{Key: 6, Start: start, End: 19}
		if start == 10 {
			t.End = 20
		} else {
			t.Left, t.Right = cutOf(uint32(start-10), start-1), cutOf(9, 19)
		}
		Expect(a.durable([]log.Record{t})).To(Succeed())
		Expect(s.Settle()).To(Succeed())
		Expect(s.Err()).To(Succeed())
	}
	seal := log.Seal{Segment: 3, Length: 40, TailCRC: 9}

	DescribeTable("Should ask its writer for a Seal, and log none",
		func(ctx SpecContext, start int64) {
			w := open(ctx)
			cut(start)
			Expect(asked).To(Equal(1))
			Expect(a.seals()).To(BeEmpty())
			seals, kept := MustSucceed2(w.SealReclaimable(nil))
			Expect(seals).To(HaveExactElements(seal))
			Expect(kept).To(BeEmpty())
			Expect(w.SealReclaimable(nil)).To(BeEmpty())
			_, held := MustSucceed2(w.Held(6))
			Expect(held).To(BeFalse())
			_, held = MustSucceed2(w.Held(7))
			Expect(held).To(BeTrue())
		},
		Entry("when a rewrite then frees enough", int64(12)),
		Entry("when it has no sample left", int64(10)),
	)

	It("Should stay open for a key that its writer keeps", func(ctx SpecContext) {
		w := open(ctx)
		cut(12)
		seals, kept := MustSucceed2(w.SealReclaimable(set.New[uint32](7, 6)))
		Expect(seals).To(BeEmpty())
		Expect(kept).To(HaveExactElements(uint32(6)))
		_, held := MustSucceed2(w.Held(6))
		Expect(held).To(BeTrue())
	})

	It("Should stay open with its writer when a rewrite would free too little", func(
		ctx SpecContext,
	) {
		w := open(ctx)
		cut(17)
		Expect(asked).To(BeZero())
		Expect(w.SealReclaimable(nil)).To(BeEmpty())
	})

	It("Should stay open with no writer when a rewrite would free too little", func() {
		cut(17)
		Expect(a.seals()).To(BeEmpty())
	})

	It("Should stay open when later samples make its dead share too small", func(
		ctx SpecContext,
	) {
		w := open(ctx)
		cut(12)
		n := MustSucceed(w.NewAlignment())
		Expect(w.Commit(nil, commit(30, n, 0, 20, 49, slot(3, 160)))).Error().
			To(Succeed())
		Expect(w.SealReclaimable(nil)).To(BeEmpty())
	})

	DescribeTable("Should seal at once with no writer",
		func(start int64) {
			cut(start)
			Expect(a.seals()).To(HaveExactElements(seal))
			Expect(segments(s.Channel(6))).To(HaveExactElements(
				HaveField("Sealed", BeTrue()),
			))
			Expect(asked).To(BeZero())
		},
		Entry("when a rewrite then frees enough", int64(12)),
		Entry("when it has no sample left", int64(10)),
	)
})

var _ = Describe("The Seals of SealReclaimable", func() {
	It("Should come in rising order of segment, one for each emptied segment", func(
		ctx SpecContext,
	) {
		const count = 32
		a := &appended{}
		h := head(100, 10)
		keys := append(make([]uint32, 0, count+1), 5)
		cuts := make([]log.Record, 0, count)
		want := make([]uint64, 0, count)
		for i := range uint32(count) {
			// Segments and keys rise in opposite directions.
			key, id := 10+i, uint64(50-i)
			keys = append(keys, key)
			h.Channels = append(h.Channels, state.NewChannel(key, state.Segment{
				ID: id, Clock: 5, Version: 1, DataType: 4, Length: 4, TailCRC: 8,
				Pointers: state.NewPointers(pointer(1, 0, 10, 10, 0, 4, 1)),
			}))
			cuts = append(cuts, &log.Tombstone{Key: key, Start: 10, End: 20})
			want = append(want, uint64(50-count+1)+uint64(i))
		}
		s := MustSucceed(state.Open(rewriting(a), h))
		a.s, a.seq = s, h.Sequence
		run(s)
		w := MustSucceed(
			s.OpenWriter(ctx, clockWriter(20, false, keys...)),
		)
		Expect(a.durable(cuts)).To(Succeed())
		Expect(s.Settle()).To(Succeed())
		Expect(s.Err()).To(Succeed())
		seals, kept := MustSucceed2(w.SealReclaimable(nil))
		Expect(kept).To(BeEmpty())
		got := make([]uint64, 0, len(seals))
		for _, seal := range seals {
			got = append(got, seal.Segment)
		}
		// The writer that logs the Seals finds each one by a binary search.
		Expect(got).To(Equal(want))
	})
})
