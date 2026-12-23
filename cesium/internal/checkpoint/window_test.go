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
	"math/rand/v2"
	"slices"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/state"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// scatter returns n sealed segments of key 5 and clock 5 or 6, from identity 1, over
// which it spreads pointers that share no stamp. Some pointers go on with the samples
// of the one before. The segments follow the pointers in time, unless mixed is true.
func scatter(r *rand.Rand, n, pointers int, mixed bool) []state.Segment {
	ptrs := make([][]state.Pointer, n)
	stamp, a := telem.TimeStamp(100), telem.NewAlignment(1, 0)
	for i := range pointers {
		if r.IntN(3) > 0 {
			stamp += telem.TimeStamp(r.IntN(20))
		}
		if r.IntN(3) == 0 {
			a = telem.NewAlignment(a.DomainIndex()+1, 0)
		}
		p := state.Pointer{First: stamp, Last: stamp, Alignment: a, Samples: 1}
		if r.IntN(3) > 0 {
			p.Samples = uint32(2 + r.IntN(5))
			p.Last += telem.TimeStamp(int(p.Samples) + r.IntN(5))
		}
		p.Length = 8 * p.Samples
		stamp, a = p.Last+1, a.AddSamples(p.Samples)
		j := i * n / pointers
		if mixed {
			j = r.IntN(n)
		}
		if held := ptrs[j]; len(held) > 0 {
			p.Offset = held[len(held)-1].Offset + held[len(held)-1].Length
		}
		ptrs[j] = append(ptrs[j], p)
	}
	segs := make([]state.Segment, n)
	for j := range segs {
		segs[j] = state.Segment{
			ID: uint64(j + 1), Clock: uint32(5 + r.IntN(2)), Version: 1, DataType: 7,
			Sealed: true, Pointers: state.NewPointers(ptrs[j]...),
		}
		if len(ptrs[j]) > 0 {
			last := ptrs[j][len(ptrs[j])-1]
			segs[j].Length = last.Offset + last.Length
		}
	}
	return segs
}

var _ = Describe("Window", func() {
	var (
		fs     *opFS
		c      *checkpoint.Owner
		mu     sync.Mutex
		heads  map[uint64][]state.Part
		ranges map[uint64]state.PartRange
	)
	openWithBudget := func(size int) {
		GinkgoHelper()
		fs = newOpFS(xfs.NewMem())
		heads, ranges = map[uint64][]state.Part{}, map[uint64]state.PartRange{}
		c = MustSucceed(checkpoint.New(checkpoint.Config{
			FS:         fs,
			DB:         db,
			LogSize:    logSize,
			OnPrepared: func(uint64, error) {},
			OnFailed:   noFailure,
			Executor:   goExec,
			PartSize:   1,
			CacheSize:  size,
			OnParted: func(
				generation uint64,
				_ []state.Tag,
				rgs []state.PartRange,
				parts []state.Part,
				_ []state.Kill,
				_ []uint64,
			) {
				mu.Lock()
				defer mu.Unlock()
				heads[generation] = parts
				ranges[generation] = state.PartRange{}
				if len(rgs) > 0 {
					ranges[generation] = rgs[0]
				}
			},
		}))
		start(c)
	}
	open := func() { openWithBudget(0) }
	// snapshot returns the state of key 5 with segs.
	snapshot := func(segs ...state.Segment) *state.Snapshot {
		return &state.Snapshot{
			Sequence: 9,
			Limits:   state.Limits{Segments: 1000, Alignments: 1000},
			Channels: []*state.Channel{state.NewChannel(5, segs...)},
		}
	}
	// switchTo writes the head of generation over s, whose sealed segments that no part
	// holds go to a new part.
	switchTo := func(generation uint64, s *state.Snapshot) {
		GinkgoHelper()
		c.Head(generation, s)
		Eventually(func() bool {
			mu.Lock()
			defer mu.Unlock()
			_, ok := heads[generation]
			return ok
		}).Should(BeTrue())
	}
	// named returns the Channel of key 5 with segs, in the range of parts of the head
	// of generation, with kills.
	named := func(
		generation uint64,
		kills []state.Kill,
		segs ...state.Segment,
	) *state.Channel {
		mu.Lock()
		defer mu.Unlock()
		ch := state.NewChannel(5, segs...)
		ch.Parts, ch.Kills = heads[generation], kills
		ch.Oldest, ch.Newest = ranges[generation].Oldest, ranges[generation].Newest
		return ch
	}

	// expectRange expects got to be the pointer want of the whole key, with the same
	// Start when its time range reaches the stamps from first to last.
	expectRange := func(
		got state.Range,
		gotOK bool,
		want state.Range,
		wantOK bool,
		first, last telem.TimeStamp,
	) {
		GinkgoHelper()
		Expect(gotOK).To(Equal(wantOK))
		if !wantOK {
			return
		}
		Expect(got.Segment.ID).To(Equal(want.Segment.ID))
		Expect(got.Pointer).To(Equal(want.Pointer))
		if want.Start <= last && want.Pointer.Last >= first {
			Expect(got.Start).To(Equal(want.Start))
		}
	}
	// expectSame expects every lookup of m from first to last to give what whole, the
	// Channel of every live segment, gives.
	expectSame := func(
		r *rand.Rand,
		m checkpoint.Merge,
		whole *state.Channel,
		first, last telem.TimeStamp,
	) {
		GinkgoHelper()
		i := whole.SearchGE(first)
		want, wantOK := whole.At(i)
		got, gotOK := m.SeekGE(first)
		expectRange(got, gotOK, want, wantOK, first, last)
		for wantOK && want.Pointer.Last < last {
			i++
			want, wantOK = whole.At(i)
			got, gotOK = m.Next(got)
			expectRange(got, gotOK, want, wantOK, first, last)
		}
		i = whole.SearchLE(last)
		want, wantOK = whole.At(i)
		got, gotOK = m.SeekLE(last)
		expectRange(got, gotOK, want, wantOK, first, last)
		for wantOK && want.Start > first {
			i--
			want, wantOK = whole.At(i)
			got, gotOK = m.Prev(got)
			expectRange(got, gotOK, want, wantOK, first, last)
		}
		if last-first > 10_000 {
			return
		}
		for range 5 {
			t := first + telem.TimeStamp(r.IntN(int(last-first)+1))
			want, wantOK = whole.At(whole.SearchGE(t))
			got, gotOK = m.SeekGE(t)
			expectRange(got, gotOK, want, wantOK, first, last)
			want, wantOK = whole.At(whole.SearchLE(t))
			got, gotOK = m.SeekLE(t)
			expectRange(got, gotOK, want, wantOK, first, last)
		}
	}

	DescribeTable("Should give with a Merge what a Channel of every live record gives "+
		"over the range",
		func(random uint64) {
			r := rand.New(rand.NewPCG(random, 7724))
			open()
			n := 12 + r.IntN(20)
			segs := scatter(r, n, n*(1+r.IntN(5)), random%2 == 1)
			held := n - r.IntN(4)
			var gone []uint64
			// Heads 2 to 5 each put a share of the first held segments in a part, and
			// the kills that a head takes leave dead marks in the parts before it.
			var kills []state.Kill
			for g := uint64(2); g <= 5; g++ {
				kills = kills[:0]
				if g > 2 && r.IntN(2) == 0 {
					id := uint64(1 + r.IntN(held*int(g-2)/4))
					kills = append(
						kills,
						state.Kill{Key: 5, Segment: id, Generation: g - 1},
					)
					gone = append(gone, id)
				}
				s := snapshot(slices.DeleteFunc(
					slices.Clone(segs[:held*int(g-1)/4]),
					func(s state.Segment) bool { return slices.Contains(gone, s.ID) },
				)...)
				s.Kills = slices.Clone(kills)
				switchTo(g, s)
			}
			// Later kills reach a read before a head takes them.
			later := r.IntN(5)
			kills = make([]state.Kill, 0, later)
			for range later {
				id := uint64(1 + r.IntN(held))
				kills = append(kills, state.Kill{Key: 5, Segment: id, Generation: 5})
				gone = append(gone, id)
			}
			live := slices.DeleteFunc(slices.Clone(segs), func(s state.Segment) bool {
				return slices.Contains(gone, s.ID)
			})
			whole := state.NewChannel(5, live...)
			ch := named(5, kills, segs[held:]...)
			full := named(5, kills, live...)
			end := whole.Last() + 20
			for range 40 {
				first := telem.TimeStamp(80 + r.IntN(int(end)-80))
				last := min(first+telem.TimeStamp(r.IntN(60)), end)
				switch r.IntN(8) {
				case 0:
					last = first
				case 1:
					first = telem.TimeStampMin
				case 2:
					last = telem.TimeStampMax
				}
				w := MustSucceed(c.Cache().Window(ch, first, last))
				Expect(w.Serves(ch, first, last)).To(BeTrue())
				expectSame(
					r,
					checkpoint.Merge{Channel: ch, Window: w},
					whole,
					first,
					last,
				)
				expectSame(
					r,
					checkpoint.Merge{Channel: full, Window: w},
					whole,
					first,
					last,
				)
				for i := whole.SearchGE(first); ; i++ {
					rg, ok := whole.At(i)
					if !ok || rg.Pointer.First > last {
						break
					}
					if rg.Segment.ID <= uint64(held) {
						Expect(w.Clocks()).To(ContainElement(rg.Segment.Clock))
					}
				}
				Expect(slices.IsSorted(w.Clocks())).To(BeTrue())
				// A window also serves each range between its nearest pointers.
				for range 10 {
					a := telem.TimeStamp(80 + r.IntN(int(end)-80))
					b := min(a+telem.TimeStamp(r.IntN(60)), end)
					if w.Serves(ch, a, b) {
						expectSame(
							r,
							checkpoint.Merge{Channel: ch, Window: w},
							whole,
							a,
							b,
						)
					}
				}
			}
		},
		Entry("in case 0", uint64(0)),
		Entry("in case 1", uint64(1)),
		Entry("in case 2", uint64(2)),
		Entry("in case 3", uint64(3)),
		Entry("in case 4", uint64(4)),
		Entry("in case 5", uint64(5)),
		Entry("in case 6", uint64(6)),
		Entry("in case 7", uint64(7)),
		Entry("in case 8", uint64(8)),
		Entry("in case 9", uint64(9)),
		Entry("in case 10", uint64(10)),
		Entry("in case 11", uint64(11)),
	)

	It("Should read only the parts that the range reaches and the nearest on each "+
		"side", func() {
		open()
		segs := make([]state.Segment, 0, 8)
		for i := range 8 {
			segs = append(segs, sealed(uint64(i+1), telem.TimeStamp(10*(i+1))))
			switchTo(uint64(i+2), snapshot(segs...))
		}
		ch := named(9, nil)
		Expect(ch.Parts).To(HaveLen(8))
		for _, id := range []uint64{1, 2, 6, 7, 8} {
			Expect(fs.Remove(checkpoint.PartName(id))).To(Succeed())
		}
		// Stamps 35 to 45 reach part 4 alone, between parts 3 and 5.
		w := MustSucceed(c.Cache().Window(ch, 35, 45))
		m := checkpoint.Merge{Channel: ch, Window: w}
		r := MustBeOk(m.SeekGE(35))
		Expect(r.Segment.ID).To(BeEquivalentTo(4))
		Expect(MustBeOk(m.Prev(r)).Segment.ID).To(BeEquivalentTo(3))
		Expect(MustBeOk(m.Next(r)).Segment.ID).To(BeEquivalentTo(5))
		Expect(c.Cache().Window(ch, 25, 45)).Error().To(SatisfyAll(
			MatchError(place.ErrCorrupt),
			MatchError(ContainSubstring("part 2 is missing")),
		))
	})

	It("Should report the variable types of only the parts that it holds", func() {
		open()
		segs := make([]state.Segment, 0, 4)
		for i := range 4 {
			seg := sealed(uint64(i+1), telem.TimeStamp(10*(i+1)))
			if i == 3 {
				seg.DataType = uint8(telem.CodeOf(telem.StringT))
			}
			segs = append(segs, seg)
			switchTo(uint64(i+2), snapshot(segs...))
		}
		ch := named(5, nil)
		Expect(MustSucceed(c.Cache().Window(ch, 10, 15)).Variable()).To(BeFalse())
		Expect(MustSucceed(c.Cache().Window(ch, 35, 45)).Variable()).To(BeTrue())
	})

	DescribeTable("Should use the alignment of the neighbor at the exclusive end",
		func(linked bool, start telem.TimeStamp, atEnd uint64) {
			open()
			a, b, d := sealed(1, 10), sealed(2, 20), sealed(3, 30)
			if linked {
				ptr := b.Pointers.At(0)
				ptr.Alignment = telem.NewAlignment(1, 1)
				b.Pointers = state.NewPointers(ptr)
			}
			switchTo(2, snapshot(a))
			switchTo(3, snapshot(a, b))
			switchTo(4, snapshot(a, b, d))
			ch := named(4, nil)
			Expect(fs.Remove(checkpoint.PartName(3))).To(Succeed())
			win := MustSucceed(c.Cache().Window(ch, 10, 19))
			m := checkpoint.Merge{Channel: ch, Window: win}
			r := MustBeOk(m.SeekGE(11))
			Expect(r.Segment.ID).To(Equal(b.ID))
			Expect(r.Start).To(Equal(start))
			Expect(MustBeOk(m.SeekLE(19)).Segment.ID).To(Equal(atEnd))
			Expect(MustBeOk(m.Prev(r)).Segment.ID).To(Equal(a.ID))
		},
		Entry("in the same stretch", true, telem.TimeStamp(11), uint64(2)),
		Entry("in another stretch", false, telem.TimeStamp(20), uint64(1)),
	)

	It("Should read only the previous part after the last stamp", func() {
		open()
		a, b := sealed(1, 10), sealed(2, 20)
		switchTo(2, snapshot(a))
		switchTo(3, snapshot(a, b))
		ch := named(3, nil)
		Expect(fs.Remove(checkpoint.PartName(1))).To(Succeed())
		win := MustSucceed(c.Cache().Window(ch, 21, 30))
		m := checkpoint.Merge{Channel: ch, Window: win}
		Expect(MustBeOk(m.SeekLE(30)).Segment.ID).To(Equal(b.ID))
		_, found := m.SeekGE(21)
		Expect(found).To(BeFalse())
	})

	It("Should serve a Channel only with the parts, the range, and the kills that it "+
		"came from", func() {
		open()
		switchTo(2, snapshot(sealed(1, 10), sealed(2, 20)))
		switchTo(3, snapshot(sealed(1, 10), sealed(2, 20), sealed(3, 30)))
		ch := named(3, nil)
		w := MustSucceed(c.Cache().Window(ch, 15, 25))
		Expect(w.Serves(ch, 11, 29)).To(BeTrue())
		Expect(w.Serves(ch, 10, 29)).To(BeFalse())
		Expect(w.Serves(ch, 11, 30)).To(BeFalse())
		Expect(w.Serves(named(3, nil, sealed(4, 40)), 11, 29)).To(BeTrue())
		kills := []state.Kill{{Key: 5, Segment: 2, Generation: 3}}
		Expect(w.Serves(named(3, kills), 11, 29)).To(BeFalse())
		Expect(w.Serves(named(2, nil), 11, 29)).To(BeFalse())
		short := named(3, nil)
		short.Newest = 1
		Expect(w.Serves(short, 11, 29)).To(BeFalse())
	})

	It("Should share an unchanged window and reload after a kill or switch", func() {
		open()
		a, b := sealed(1, 10), sealed(2, 20)
		switchTo(2, snapshot(a, b))
		load := func(ch *state.Channel) *checkpoint.Window {
			GinkgoHelper()
			return MustSucceed(c.Cache().Window(ch, 10, 20))
		}
		first := load(named(2, nil))
		Expect(load(named(2, nil, sealed(3, 30)))).To(BeIdenticalTo(first))
		ch := named(2, []state.Kill{{Key: 5, Segment: 1, Generation: 2}})
		second := load(ch)
		m := checkpoint.Merge{Channel: ch, Window: second}
		Expect(MustBeOk(m.SeekGE(10)).Segment.ID).To(BeEquivalentTo(2))
		switchTo(3, snapshot(a, b, sealed(3, 30)))
		ch = named(3, nil)
		third := load(ch)
		Expect(third).ToNot(BeIdenticalTo(first))
		m = checkpoint.Merge{Channel: ch, Window: third}
		Expect(MustBeOk(m.SeekGE(10)).Segment.ID).To(BeEquivalentTo(1))
	})

	It("Should keep the latest window after a read of an older head", func() {
		open()
		a, b := sealed(1, 10), sealed(2, 20)
		switchTo(2, snapshot(a))
		old := named(2, nil)
		switchTo(3, snapshot(a, b))
		now := named(3, nil)
		latest := MustSucceed(c.Cache().Window(now, 10, 20))
		prior := MustSucceed(c.Cache().Window(old, 10, 20))
		m := checkpoint.Merge{Channel: old, Window: prior}
		_, found := m.SeekGE(20)
		Expect(found).To(BeFalse())
		Expect(c.Cache().Window(now, 10, 20)).To(BeIdenticalTo(latest))
		m = checkpoint.Merge{Channel: now, Window: latest}
		Expect(MustBeOk(m.SeekGE(20)).Segment.ID).To(Equal(b.ID))
	})

	It("Should refuse a forgotten part after a window hit", func() {
		open()
		switchTo(2, snapshot(sealed(1, 10)))
		ch := named(2, nil)
		w := MustSucceed(c.Cache().Window(ch, 10, 10))
		Expect(c.Cache().Window(ch, 10, 10)).To(BeIdenticalTo(w))
		c.Cache().Forget(1)
		Expect(c.Cache().Window(ch, 10, 10)).Error().To(
			MatchError(ContainSubstring("part 1 is not one that the cache names")),
		)
	})

	It("Should leave room for the part order when it caches a window", func() {
		openWithBudget(800)
		switchTo(2, snapshot(sealed(1, 10)))
		ch := named(2, nil)
		first := MustSucceed(c.Cache().Window(ch, 10, 10))
		Expect(c.Cache().Window(ch, 10, 10)).ToNot(BeIdenticalTo(first))
		m := checkpoint.Merge{Channel: ch, Window: first}
		Expect(MustBeOk(m.SeekGE(10)).Segment.ID).To(BeEquivalentTo(1))
	})

	It("Should evict a window when the next one fills the budget", func() {
		openWithBudget(1100)
		switchTo(2, snapshot(sealed(1, 10), sealed(2, 20)))
		ch := named(2, nil)
		get := func(t telem.TimeStamp) *checkpoint.Window {
			GinkgoHelper()
			return MustSucceed(c.Cache().Window(ch, t, t))
		}
		first := get(10)
		Expect(get(10)).To(BeIdenticalTo(first))
		second := get(20)
		Expect(get(20)).To(BeIdenticalTo(second))
		Expect(get(10)).ToNot(BeIdenticalTo(first))
	})

	It("Should give the pointers of the Channel alone with no Window", func() {
		ch := state.NewChannel(5, sealed(1, 10), sealed(2, 20))
		expectSame(
			rand.New(rand.NewPCG(1, 1)),
			checkpoint.Merge{Channel: ch},
			ch,
			0,
			30,
		)
	})

	It("Should refuse a Channel whose head names no part of its range", func() {
		open()
		switchTo(2, snapshot(sealed(1, 10)))
		ch := named(2, nil)
		ch.Newest = 7
		Expect(c.Cache().Window(ch, 0, 30)).Error().To(
			MatchError(ContainSubstring("which its head does not name")),
		)
		c.Cache().Forget(1)
		Expect(c.Cache().Window(named(2, nil), 0, 30)).Error().To(
			MatchError(ContainSubstring("part 1 is not one that the cache names")),
		)
	})
})
