// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package late_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer/late"
	"github.com/synnaxlabs/x/telem"
)

func at(s int) telem.TimeStamp { return telem.TimeStamp(s) * telem.SecondTS }

var _ = Describe("Fills", func() {
	const (
		a channel.Key = 1
		b channel.Key = 2
	)

	fill := func(key channel.Key, start, end int) late.Fill {
		return late.Fill{Channel: key, TimeRange: at(start).Range(at(end))}
	}

	// fillsOf returns the fills of taken.
	fillsOf := func(taken []late.Taken) []late.Fill {
		spans := make([]late.Fill, len(taken))
		for i, t := range taken {
			spans[i] = t.Fill
		}
		return spans
	}

	type positions = map[channel.Key]telem.TimeStamp

	var fills *late.Fills

	BeforeEach(func() {
		fills = late.NewFills(0)
		fills.Track(channel.Keys{a, b})
	})

	Describe("Start", func() {
		It("Should replace every fill with the ones it is given", func() {
			Expect(fills.Started()).To(BeFalse())
			fills.Start(at(0))
			Expect(fills.Started()).To(BeTrue())
			Expect(fills.Add(fill(a, 1, 2))).To(BeTrue())
			fills.Start(at(0), fill(b, 5, 6))
			Expect(fills.All()).To(Equal([]late.Fill{fill(b, 5, 6)}))
		})
	})

	Describe("SetStart", func() {
		It("Should start a stream that owes nothing", func() {
			fills.SetStart(at(10))
			Expect(fills.Started()).To(BeTrue())
			Expect(fills.Add(fill(a, 5, 15))).To(BeTrue())
			Expect(fills.All()).To(Equal([]late.Fill{fill(a, 10, 15)}))
		})

		It("Should keep the part of each fill from the new start on", func() {
			fills.Start(at(0), fill(a, 1, 2), fill(a, 5, 15), fill(b, 20, 30))
			fills.SetStart(at(10))
			Expect(fills.All()).To(Equal([]late.Fill{fill(a, 10, 15), fill(b, 20, 30)}))
		})

		It("Should take fills from before the old start after an earlier one", func() {
			fills.Start(at(10), fill(a, 10, 20))
			fills.SetStart(at(0))
			Expect(fills.Add(fill(a, 5, 6))).To(BeTrue())
			Expect(fills.All()).To(Equal([]late.Fill{fill(a, 5, 6), fill(a, 10, 20)}))
		})

		It("Should make a taken fill pending again", func() {
			fills.Start(at(0), fill(a, 10, 20))
			fills.Take(nil)
			fills.SetStart(at(0))
			_, again := fills.Take(nil)
			Expect(fillsOf(again)).To(ConsistOf(fill(a, 10, 20)))
		})
	})

	Describe("Add", func() {
		It("Should ignore a fill before Start", func() {
			Expect(fills.Add(fill(a, 1, 2))).To(BeFalse())
			fills.Start(at(0))
			Expect(fills.All()).To(BeEmpty())
		})

		DescribeTable("Should keep what the stream owes",
			func(added []late.Fill, last bool, want ...late.Fill) {
				fills.Start(at(10))
				var changed bool
				for _, f := range added {
					changed = fills.Add(f)
				}
				Expect(changed).To(Equal(last))
				Expect(fills.All()).To(Equal(want))
			},
			Entry("each of two spans with a gap",
				[]late.Fill{fill(a, 30, 40), fill(a, 10, 20)}, true,
				fill(a, 10, 20), fill(a, 30, 40)),
			Entry("one span for two that touch",
				[]late.Fill{fill(a, 10, 20), fill(a, 20, 30)}, true,
				fill(a, 10, 30)),
			Entry("one span for three that overlap",
				[]late.Fill{
					fill(a, 10, 20), fill(a, 30, 40), fill(a, 15, 35),
				}, true,
				fill(a, 10, 40)),
			Entry("no change for a span inside another",
				[]late.Fill{fill(a, 10, 20), fill(a, 12, 14)}, false,
				fill(a, 10, 20)),
			Entry("the same span of two channels",
				[]late.Fill{fill(a, 10, 20), fill(b, 10, 20)}, true,
				fill(a, 10, 20), fill(b, 10, 20)),
			Entry("only the part from the start on",
				[]late.Fill{fill(a, 5, 15)}, true,
				fill(a, 10, 15)),
		)

		It("Should join the two nearest spans of a channel above 1,000", func() {
			fills.Start(at(0))
			Expect(fills.Add(fill(b, 1, 2))).To(BeTrue())
			want := make([]late.Fill, 0, 1001)
			for i := range 1001 {
				start := 20 * i
				if i == 501 {
					// The gap before this span is 5 s, and every other one 10 s or
					// more.
					start -= 5
				}
				span := fill(a, start, 20*i+10)
				Expect(fills.Add(span)).To(BeTrue())
				if i == 501 {
					want[500].TimeRange.End = span.TimeRange.End
				} else {
					want = append(want, span)
				}
			}
			Expect(want).To(HaveLen(1000))
			Expect(fills.All()).To(Equal(append(want, fill(b, 1, 2))))
		})

		DescribeTable("Should share the limit of all channels between them",
			func(most int, want ...late.Fill) {
				fills = late.NewFills(most)
				fills.Track(channel.Keys{a, b})
				fills.Start(at(0))
				for _, f := range []late.Fill{
					fill(a, 1, 2), fill(a, 3, 4), fill(a, 9, 10), fill(b, 1, 2),
				} {
					Expect(fills.Add(f)).To(BeTrue())
				}
				Expect(fills.All()).To(Equal(want))
			},
			Entry("with two fills for each", 4,
				fill(a, 1, 4), fill(a, 9, 10), fill(b, 1, 2)),
			Entry("with one for each when the limit is lower than that", 1,
				fill(a, 1, 10), fill(b, 1, 2)),
		)

		It("Should lower the share of a channel when more are tracked", func() {
			fills = late.NewFills(2)
			fills.Track(channel.Keys{a})
			fills.Start(at(0))
			Expect(fills.Add(fill(a, 1, 2))).To(BeTrue())
			Expect(fills.Add(fill(a, 5, 6))).To(BeTrue())
			Expect(fills.All()).To(HaveLen(2))
			fills.Track(channel.Keys{a, b})
			Expect(fills.All()).To(Equal([]late.Fill{fill(a, 1, 6)}))
		})

		DescribeTable("Should ignore what the stream does not owe",
			func(f late.Fill) {
				fills.Start(at(10))
				Expect(fills.Add(f)).To(BeFalse())
				Expect(fills.All()).To(BeEmpty())
			},
			Entry("a span before the start", fill(a, 5, 10)),
			Entry("an empty span", fill(a, 12, 12)),
			Entry("a channel that is not tracked", fill(9, 10, 20)),
		)
	})

	Describe("MoveBack", func() {
		It("Should ignore an untracked channel, and a call before Start", func() {
			Expect(fills.MoveBack(a, at(1))).To(BeFalse())
			fills.Start(at(0))
			Expect(fills.MoveBack(3, at(1))).To(BeFalse())
			from := positions{a: at(5), 3: at(5)}
			Expect(fills.Lower(from)).To(Equal(from))
		})

		It("Should go back to the earliest end, but not past the start", func() {
			fills.Start(at(2))
			from := positions{a: at(9), b: at(9)}
			Expect(fills.MoveBack(a, at(5))).To(BeTrue())
			Expect(fills.MoveBack(a, at(7))).To(BeTrue())
			Expect(fills.MoveBack(b, 0)).To(BeTrue())
			Expect(fills.Lower(from)).To(Equal(positions{a: at(5), b: at(2)}))
			Expect(from).To(Equal(positions{a: at(9), b: at(9)}))
		})

		It("Should forget it for a channel that the stream leaves out", func() {
			fills.Start(at(0))
			Expect(fills.MoveBack(a, at(5))).To(BeTrue())
			fills.Track(channel.Keys{b})
			fills.Track(channel.Keys{a, b})
			from := positions{a: at(9)}
			Expect(fills.Lower(from)).To(Equal(from))
		})

		It("Should forget it at a new Start", func() {
			fills.Start(at(0))
			Expect(fills.MoveBack(a, at(5))).To(BeTrue())
			fills.Start(at(0))
			from := positions{a: at(9)}
			Expect(fills.Lower(from)).To(Equal(from))
		})

		It("Should not go past a start that SetStart moves", func() {
			fills.Start(at(0))
			Expect(fills.MoveBack(a, at(5))).To(BeTrue())
			fills.SetStart(at(7))
			Expect(fills.Lower(positions{a: at(9)})).To(Equal(positions{a: at(7)}))
		})
	})

	Describe("Lower", func() {
		It("Should not move a position forward, or add a channel", func() {
			fills.Start(at(0))
			Expect(fills.MoveBack(a, at(5))).To(BeTrue())
			Expect(fills.MoveBack(b, at(5))).To(BeTrue())
			Expect(fills.Lower(positions{a: at(3)})).To(Equal(positions{a: at(3)}))
		})
	})

	Describe("TakeBack", func() {
		It("Should return each move back once, until a restart", func() {
			fills.Start(at(0))
			Expect(fills.MoveBack(a, at(5))).To(BeTrue())
			to, taken := fills.TakeBack()
			Expect(to).To(Equal(positions{a: at(5)}))
			Expect(taken).To(HaveLen(1))
			to, taken = fills.TakeBack()
			Expect(to).To(BeEmpty())
			Expect(taken).To(BeEmpty())
			fills.Restart()
			to, _ = fills.TakeBack()
			Expect(to).To(Equal(positions{a: at(5)}))
		})
	})

	Describe("ConfirmBack", func() {
		It("Should drop a move back", func() {
			fills.Start(at(0))
			Expect(fills.MoveBack(a, at(5))).To(BeTrue())
			_, taken := fills.TakeBack()
			fills.ConfirmBack(taken)
			Expect(fills.Lower(positions{a: at(9)})).To(Equal(positions{a: at(9)}))
		})

		It("Should keep a later move back of the same channel", func() {
			fills.Start(at(0))
			Expect(fills.MoveBack(a, at(5))).To(BeTrue())
			_, taken := fills.TakeBack()
			Expect(fills.MoveBack(a, at(6))).To(BeTrue())
			fills.ConfirmBack(taken)
			Expect(fills.Lower(positions{a: at(9)})).To(Equal(positions{a: at(5)}))
			to, _ := fills.TakeBack()
			Expect(to).To(Equal(positions{a: at(5)}))
		})
	})

	Describe("Track", func() {
		It("Should drop the fills of the channels that it leaves out", func() {
			fills.Start(at(0))
			Expect(fills.Add(fill(a, 3, 4))).To(BeTrue())
			Expect(fills.Add(fill(b, 3, 4))).To(BeTrue())
			fills.Track(channel.Keys{b})
			Expect(fills.All()).To(Equal([]late.Fill{fill(b, 3, 4)}))
			fills.Track(nil)
			Expect(fills.All()).To(BeEmpty())
		})

		It("Should drop a taken fill of a channel that it leaves out", func() {
			fills.Start(at(0), fill(a, 10, 20))
			fills.Take(nil)
			fills.Track(channel.Keys{b})
			Expect(fills.All()).To(BeEmpty())
		})
	})

	Describe("Take", func() {
		It("Should cut each fill at the position of its channel", func() {
			fills.Start(at(0), fill(a, 10, 20), fill(a, 30, 40), fill(b, 10, 20))
			behind, ahead := fills.Take(map[channel.Key]telem.TimeStamp{a: at(15)})
			Expect(fillsOf(behind)).To(ConsistOf(fill(a, 10, 15)))
			Expect(fillsOf(ahead)).To(ConsistOf(
				fill(a, 15, 20), fill(a, 30, 40), fill(b, 10, 20),
			))
		})

		It("Should return each fill once, and owe it until a confirm", func() {
			fills.Start(at(0), fill(a, 10, 20))
			_, ahead := fills.Take(nil)
			Expect(fillsOf(ahead)).To(ConsistOf(fill(a, 10, 20)))
			behind, ahead := fills.Take(nil)
			Expect(behind).To(BeEmpty())
			Expect(ahead).To(BeEmpty())
			Expect(fills.All()).To(ConsistOf(fill(a, 10, 20)))
		})
	})

	Describe("Confirm", func() {
		It("Should drop the part of a fill before the confirmed time", func() {
			fills.Start(at(0), fill(a, 10, 20))
			_, ahead := fills.Take(nil)
			fills.Confirm(map[uint64]telem.TimeStamp{ahead[0].Key: at(15)})
			Expect(fills.All()).To(ConsistOf(fill(a, 15, 20)))
			fills.Confirm(map[uint64]telem.TimeStamp{ahead[0].Key: at(12)})
			Expect(fills.All()).To(ConsistOf(fill(a, 15, 20)))
			fills.Confirm(map[uint64]telem.TimeStamp{ahead[0].Key: at(20)})
			Expect(fills.All()).To(BeEmpty())
		})

		It("Should keep a later fill of the same span", func() {
			fills.Start(at(0), fill(a, 10, 20))
			_, ahead := fills.Take(nil)
			Expect(fills.Add(fill(a, 10, 20))).To(BeTrue())
			fills.Confirm(map[uint64]telem.TimeStamp{ahead[0].Key: at(20)})
			Expect(fills.All()).To(ConsistOf(fill(a, 10, 20)))
		})
	})

	Describe("ConfirmFrom", func() {
		It("Should drop the part of a fill from the confirmed time on", func() {
			fills.Start(at(0), fill(a, 10, 20))
			_, ahead := fills.Take(nil)
			fills.ConfirmFrom(map[uint64]telem.TimeStamp{ahead[0].Key: at(15)})
			Expect(fills.All()).To(ConsistOf(fill(a, 10, 15)))
			fills.ConfirmFrom(map[uint64]telem.TimeStamp{ahead[0].Key: at(18)})
			Expect(fills.All()).To(ConsistOf(fill(a, 10, 15)))
			fills.ConfirmFrom(map[uint64]telem.TimeStamp{ahead[0].Key: at(10)})
			Expect(fills.All()).To(BeEmpty())
		})

		It("Should keep a later fill of the same span", func() {
			fills.Start(at(0), fill(a, 10, 20))
			_, ahead := fills.Take(nil)
			Expect(fills.Add(fill(a, 10, 20))).To(BeTrue())
			fills.ConfirmFrom(map[uint64]telem.TimeStamp{ahead[0].Key: at(10)})
			Expect(fills.All()).To(ConsistOf(fill(a, 10, 20)))
		})
	})

	Describe("Restart", func() {
		It("Should return the unconfirmed part of each taken fill again", func() {
			fills.Start(at(0), fill(a, 10, 20))
			_, ahead := fills.Take(nil)
			fills.Confirm(map[uint64]telem.TimeStamp{ahead[0].Key: at(15)})
			fills.Restart()
			_, again := fills.Take(nil)
			Expect(fillsOf(again)).To(ConsistOf(fill(a, 15, 20)))
		})

		It("Should ignore a confirm of a fill taken before it", func() {
			fills.Start(at(0), fill(a, 10, 20))
			_, ahead := fills.Take(nil)
			fills.Restart()
			fills.Confirm(map[uint64]telem.TimeStamp{ahead[0].Key: at(20)})
			Expect(fills.All()).To(ConsistOf(fill(a, 10, 20)))
		})
	})
})
