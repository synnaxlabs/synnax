// Copyright 2026 Synnax Labs, Inc.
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
	"fmt"
	"slices"
	"sync"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Load", func() {
	It("Should report a publish after the loads", func() {
		s := MustSucceed(state.Open(config(&appended{}), sample()))
		run(s)
		Expect(s.Settle()).To(Succeed())
		chs := make([]*state.Channel, 2)
		count := s.Load([]uint32{6, 5}, chs)
		Expect(chs[0].Key).To(Equal(uint32(6)))
		Expect(chs[1].Key).To(Equal(uint32(5)))
		Expect(s.Count()).To(Equal(count))
		Expect(s.Durable(10, []log.Record{&log.Drop{Key: 6}})).To(Succeed())
		Eventually(s.Count).ShouldNot(Equal(count))
	})

	It("Should give one state of a clock and its key while their writer and a writer "+
		"of other keys commit", func(ctx SpecContext) {
		s := MustSucceed(state.Open(config(&appended{}), &state.Snapshot{}))
		run(s)
		var (
			stop    atomic.Bool
			writers sync.WaitGroup
		)
		// Each commit of a writer adds one sample to its clock and to its key.
		for _, keys := range [][2]uint32{{1, 2}, {3, 4}} {
			w := MustSucceed(s.OpenWriter(ctx, state.WriterConfig{
				Keys: []state.WriterKey{
					{Key: keys[0], DataType: 4}, {Key: keys[1], DataType: 4},
				},
				Clock: keys[0],
				Start: 1,
			}))
			clock, data := MustSucceed(w.NewSegment(keys[0])),
				MustSucceed(w.NewSegment(keys[1]))
			number := MustSucceed(w.NewAlignment())
			writers.Go(func() {
				defer GinkgoRecover()
				for i := uint32(0); !stop.Load(); i++ {
					Expect(w.Commit(nil, &log.Commit{
						Samples:   1,
						Alignment: uint64(telem.NewAlignment(number, i)),
						First:     int64(i + 1),
						Last:      int64(i + 1),
						Slots: []log.Slot{
							{Segment: clock, Length: 8 * (i + 1)},
							{Segment: data, Length: 4 * (i + 1)},
						},
					})).Error().To(Succeed())
				}
				Expect(w.Close()).To(Succeed())
			})
		}
		chs := make([]*state.Channel, 2)
		Eventually(func() bool { return s.Channel(2) != nil }).Should(BeTrue())
		last := telem.TimeStampMin
		for range 20000 {
			before := s.Count()
			if count := s.Load([]uint32{1, 2}, chs); count < before || count%2 != 0 {
				Fail(
					fmt.Sprintf(
						"the load returned %d after a count of %d",
						count,
						before,
					),
				)
			}
			at := chs[0].Last()
			if at != chs[1].Last() || at < last {
				Fail(fmt.Sprintf(
					"the clock ends at %d and its key at %d, after a load at %d",
					at, chs[1].Last(), last,
				))
			}
			last = at
		}
		stop.Store(true)
		writers.Wait()
	})

	It("Should set the Channel of a key with no segment to nil", func() {
		s := MustSucceed(state.Open(config(&appended{}), sample()))
		run(s)
		Eventually(func() *state.Channel { return s.Channel(6) }).
			Should(HaveField("Key", uint32(6)))
		chs := []*state.Channel{nil, {Key: 9}}
		s.Load([]uint32{6, 9}, chs)
		Expect(chs[0].Key).To(Equal(uint32(6)))
		Expect(chs[1]).To(BeNil())
	})
})

var _ = Describe("Keys", func() {
	It("Should return each key that the state holds, and leave out one that a Drop "+
		"took out", func() {
		s := MustSucceed(state.Open(config(&appended{}), sample()))
		run(s)
		Expect(s.Settle()).To(Succeed())
		Expect(slices.Collect(s.Keys())).To(ConsistOf(uint32(5), uint32(6)))
		Expect(s.Durable(10, []log.Record{&log.Drop{Key: 6}})).To(Succeed())
		Expect(s.Settle()).To(Succeed())
		Expect(slices.Collect(s.Keys())).To(ConsistOf(uint32(5)))
	})
})

var _ = Describe("Cuts", func() {
	It("Should count the Tombstones of a key in what readers see", func() {
		s := MustSucceed(state.Open(config(&appended{}), sample()))
		run(s)
		MustSucceed(s.Snapshot())
		Expect(s.Channel(6).Cuts).To(BeZero())
		Expect(s.Durable(10, []log.Record{&log.Tombstone{
			Key: 6, Start: 0, End: 25,
			Right: cutOf(2, 30),
		}})).To(Succeed())
		Eventually(func() uint64 { return s.Channel(6).Cuts }).Should(Equal(uint64(1)))
		Expect(s.Channel(5).Cuts).To(BeZero())
	})

	It("Should not count a Tombstone that takes no sample of the key", func() {
		s := MustSucceed(state.Open(config(&appended{}), sample()))
		run(s)
		Expect(s.Durable(10, []log.Record{
			&log.Tombstone{Key: 6, Start: 1000, End: 2000},
		})).To(Succeed())
		Expect(s.Settle()).To(Succeed())
		Expect(s.Err()).To(Succeed())
		Expect(s.Channel(6).Cuts).To(BeZero())
	})

	Describe("Of a clock with a new segment", func() {
		var (
			a  *appended
			s  *state.State
			w  *state.Writer
			id uint64
		)
		BeforeEach(func() {
			a = &appended{}
			s = MustSucceed(state.Open(config(a), sample()))
			a.s, a.seq = s, sample().Sequence
			run(s)
			w = MustSucceed(
				s.OpenWriter(context.Background(), clockWriter(100, false, 9)),
			)
			id = MustSucceed(w.NewSegment(9))
		})
		commitOne := func() *log.Commit {
			GinkgoHelper()
			n := MustSucceed(w.NewAlignment())
			c := commit(1, n, 0, 100, 100, slot(id, 8))
			Expect(w.Commit(nil, c)).Error().To(Succeed())
			Expect(pointerList(segments(s.Channel(9))[0].Pointers)).To(HaveLen(1))
			return c
		}

		// taken100 is the Taken of the sample that commitOne commits.
		taken100 := []state.Taken{{Key: 9, TimeRange: telem.TimeStamp(100).Range(101)}}

		DescribeTable("Should count each take back of visible samples, and no other "+
			"change",
			func(change func(), cuts uint64) {
				change()
				Expect(s.Channel(9).Cuts).To(Equal(cuts))
			},
			Entry("a take back of a segment with a durable Create", func() {
				commitOne()
				Expect(a.durable([]log.Record{create(id, 9, 9)})).To(Succeed())
				seals, taken := MustSucceed2(w.TakeBack())
				Expect(seals).To(HaveLen(1))
				Expect(taken).To(Equal(taken100))
				Expect(pointerList(segments(s.Channel(9))[0].Pointers)).To(BeEmpty())
			}, uint64(1)),
			Entry("a take back of a segment sealed with no durable Seal", func() {
				c := commitOne()
				Expect(a.durable([]log.Record{create(id, 9, 9), c})).To(Succeed())
				n := MustSucceed(w.NewAlignment())
				Expect(w.Commit(nil, commit(1, n, 0, 200, 200, slot(id, 16)))).
					Error().To(Succeed())
				Expect(MustSucceed(w.Seal(9)).Length).To(Equal(uint32(16)))
				seals, taken := MustSucceed2(w.TakeBack())
				Expect(
					seals,
				).To(Equal([]log.Seal{{Segment: id, Length: 8, TailCRC: 24}}))
				Expect(taken).To(Equal([]state.Taken{
					{Key: 9, TimeRange: telem.TimeStamp(200).Range(201)},
				}))
				segs := segments(s.Channel(9))
				Expect(segs).To(HaveLen(1))
				Expect(segs[0].Sealed).To(BeTrue())
				Expect(pointerList(segs[0].Pointers)).To(HaveLen(1))
			}, uint64(1)),
			Entry("a take back of a segment with no durable Create", func() {
				commitOne()
				seals, taken := MustSucceed2(w.TakeBack())
				Expect(seals).To(BeEmpty())
				Expect(taken).To(Equal(taken100))
				Expect(s.Channel(9)).To(emptyChannel())
			}, uint64(1)),
			Entry("an unknown take back of a segment with no durable Create", func() {
				commitOne()
				Expect(w.TakeBackUnknown()).To(Equal(taken100))
				Expect(pointerList(segments(s.Channel(9))[0].Pointers)).To(BeEmpty())
			}, uint64(1)),
			Entry("a take back of a segment whose commits are all durable", func() {
				c := commitOne()
				Expect(a.durable([]log.Record{create(id, 9, 9), c})).To(Succeed())
				Expect(w.TakeBack()).To(HaveLen(1))
				Expect(pointerList(segments(s.Channel(9))[0].Pointers)).To(HaveLen(1))
			}, uint64(0)),
			Entry("a take back of a segment with no durable Create and no sample",
				func() {
					Expect(w.TakeBack()).To(BeEmpty())
					Expect(s.Channel(9)).To(emptyChannel())
				}, uint64(0)),
			Entry("an unknown take back of a segment with no sample", func() {
				Expect(w.TakeBackUnknown()).To(BeEmpty())
				Expect(segments(s.Channel(9))[0].Sealed).To(BeTrue())
			}, uint64(0)),
			Entry("a commit", func() { commitOne() }, uint64(0)),
			Entry("a switch that drops the segment, which holds no sample, as no "+
				"durable Create made it", func() {
				Expect(w.Close()).To(Succeed())
				Expect(s.Switch(4)).To(Succeed())
				Eventually(a.switched).Should(HaveLen(1))
				Expect(s.Channel(9)).To(emptyChannel())
			}, uint64(0)),
		)

		It("Should give a read of the clock a new load with the same Cuts after a "+
			"switch drops the segment, so the read keeps loading", func() {
			chs := make([]*state.Channel, 1)
			before := s.Load([]uint32{9}, chs)
			cuts := chs[0].Cuts
			Expect(w.Close()).To(Succeed())
			Expect(s.Switch(4)).To(Succeed())
			Eventually(a.switched).Should(HaveLen(1))
			Expect(s.Load([]uint32{9}, chs)).To(BeNumerically(">", before))
			Expect(chs[0]).To(emptyChannel())
			Expect(chs[0].Cuts).To(Equal(cuts))
		})
	})
})
