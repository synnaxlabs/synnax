// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cover_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/cover"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/engine"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Coverage", func() {
	const covered, uncovered, unknown channel.Key = 1, 2, 3
	var (
		deletes *engine.Deletes
		c       *cover.Coverage
		tr      = telem.TimeStamp(5).Range(9)
		both    = channel.Keys{covered, uncovered}
	)
	BeforeEach(func() {
		deletes = engine.NewDeletes()
		c = cover.New(deletes)
		deletes.Track(both)
		c.Track(both)
	})
	// lose loses samples of the channel with key, and returns the new deletes.
	lose := func(key channel.Key, crosses bool) []engine.Delete {
		GinkgoHelper()
		before := len(deletes.All())
		Expect(c.Lose(key, tr, 5, crosses)).To(BeTrue())
		return deletes.All()[before:]
	}
	// read makes the policies cover keys, as of the commit with number seq, which was
	// delivered. It returns true when a delete that waited crosses.
	read := func(seq uint64, keys ...channel.Key) (crosses bool) {
		GinkgoHelper()
		Expect(c.Deliver(seq, cover.ChangeNone)).To(BeFalse())
		return c.Set(cover.Policies{Seq: seq, Covered: set.New(keys...)})
	}
	crossed := HaveExactElements(HaveField("Kept", false))
	kept := HaveExactElements(HaveField("Kept", true))

	Describe("Lose", func() {
		BeforeEach(func() { read(4, covered) })

		It("Should let a delete of a covered channel cross", func() {
			Expect(lose(covered, true)).To(crossed)
			Expect(deletes.Ends()).To(HaveKeyWithValue(covered, telem.TimeStamp(5)))
			Expect(c.TakeEnds()).To(BeEmpty())
		})

		It("Should keep there what must not cross in any case", func() {
			Expect(lose(covered, false)).To(kept)
		})

		It("Should keep only the lowest end of a channel that nothing copies", func() {
			for _, end := range []telem.TimeStamp{7, 3, 6} {
				Expect(c.Lose(uncovered, tr, end, true)).To(BeTrue())
			}
			Expect(deletes.All()).To(BeEmpty())
			Expect(c.TakeEnds()).To(Equal(
				map[channel.Key]telem.TimeStamp{uncovered: 3},
			))
			Expect(c.TakeEnds()).To(BeEmpty())
		})

		It("Should note nothing of a channel that the other Core never got", func() {
			read(5, covered, unknown)
			Expect(c.Lose(unknown, tr, 5, true)).To(BeFalse())
			read(6, covered)
			Expect(c.Lose(unknown, tr, 5, true)).To(BeFalse())
			Expect(deletes.All()).To(BeEmpty())
			Expect(c.TakeEnds()).To(BeEmpty())
		})
	})

	Describe("Track", func() {
		It("Should drop the end of a channel that it does not track any more", func() {
			Expect(lose(uncovered, true)).To(BeEmpty())
			c.Track(channel.Keys{covered})
			Expect(c.TakeEnds()).To(BeEmpty())
		})

		It("Should drop a delete that waits, also when the channel comes back", func() {
			Expect(lose(covered, true)).To(BeEmpty())
			c.Track(channel.Keys{uncovered})
			c.Track(both)
			Expect(read(4, covered)).To(BeFalse())
			Expect(deletes.All()).To(BeEmpty())
		})
	})

	Describe("ChangePolicy", func() {
		It(
			"Should keep there what is deleted right after a policy changed, until a set "+
				"has read the change",
			func() {
				read(4, covered)
				c.Deliver(5, cover.ChangePolicy)
				Expect(lose(covered, true)).To(kept)
				Expect(read(5, covered)).To(BeTrue())
				Expect(deletes.All()).To(HaveExactElements(
					HaveField("Kept", true),
					engine.Delete{Channels: channel.Keys{covered}, TimeRange: tr},
				))
				Expect(deletes.Ends()).To(HaveKeyWithValue(covered, telem.TimeStamp(5)))
				Expect(read(6, covered)).To(BeFalse())
			},
		)

		It("Should never let samples cross that no person deleted", func() {
			read(4, covered)
			c.Deliver(5, cover.ChangePolicy)
			Expect(lose(covered, false)).To(kept)
			Expect(read(5, covered)).To(BeFalse())
			Expect(deletes.All()).To(kept)
		})

		DescribeTable(
			"Should let a delete cross only when a set read the policies from "+
				"when it was made",
			func(before, after []uint64, seq uint64, crosses bool) {
				read(4, covered)
				for _, change := range before {
					c.Deliver(change, cover.ChangePolicy)
				}
				Expect(lose(covered, true)).To(kept)
				for _, change := range after {
					c.Deliver(change, cover.ChangePolicy)
				}
				Expect(read(seq, covered)).To(Equal(crosses))
			},
			Entry("change, delete, read", []uint64{5}, nil, uint64(5), true),
			Entry("change, delete, read of a later commit that changed no policy",
				[]uint64{5}, nil, uint64(9), true),
			Entry("change, change, delete, read",
				[]uint64{5, 6}, nil, uint64(6), true),
			Entry("change, delete, change, read of both",
				[]uint64{5}, []uint64{7}, uint64(7), false),
			Entry("change, delete, change, read of the first",
				[]uint64{5}, []uint64{7}, uint64(6), true),
			Entry("change, delete, two changes, read of the first",
				[]uint64{5}, []uint64{7, 8}, uint64(6), true),
			Entry("change, delete, two changes, read of all but the last",
				[]uint64{5}, []uint64{7, 8}, uint64(7), false),
			Entry("change, delete, read of the time before both",
				[]uint64{5}, nil, uint64(4), false),
		)

		It("Should go on waiting after a set that did not read the change", func() {
			c.Deliver(5, cover.ChangePolicy)
			Expect(lose(covered, true)).To(BeEmpty())
			Expect(read(4, covered)).To(BeFalse())
			Expect(read(5, covered)).To(BeTrue())
			Expect(deletes.All()).To(crossed)
		})

		It("Should change nothing once a set has read its commit", func() {
			read(5, covered)
			c.Deliver(5, cover.ChangePolicy)
			Expect(lose(covered, true)).To(crossed)
		})
	})

	Describe("Set", func() {
		It("Should let nothing cross before the first one, which then decides", func() {
			Expect(lose(covered, true)).To(BeEmpty())
			Expect(lose(uncovered, true)).To(BeEmpty())
			Expect(read(0, covered)).To(BeTrue())
			Expect(deletes.All()).To(HaveExactElements(
				engine.Delete{Channels: channel.Keys{covered}, TimeRange: tr},
			))
			Expect(c.TakeEnds()).To(HaveLen(2))
			Expect(lose(covered, true)).To(BeEmpty())
			Expect(deletes.All()).To(crossed)
		})

		It("Should keep there what waited when the other Core keeps deletes", func() {
			c.Deliver(5, cover.ChangePolicy)
			Expect(lose(covered, true)).To(BeEmpty())
			c.Deliver(6, cover.ChangeNone)
			Expect(c.Set(cover.Policies{
				Seq: 5, Covered: set.New(covered), KeepsDeleted: true,
			})).To(BeFalse())
			Expect(read(6, covered)).To(BeFalse())
			Expect(deletes.All()).To(BeEmpty())
		})

		It(
			"Should keep there what is deleted while the other Core keeps deletes",
			func() {
				c.Set(cover.Policies{
					Seq: 4, Covered: set.New(covered), KeepsDeleted: true,
				})
				Expect(lose(covered, true)).To(kept)
				read(5, covered)
				Expect(lose(covered, true)).To(crossed)
			},
		)

		It("Should not end the doubt of a commit that it did not read", func() {
			c.Deliver(5, cover.ChangePolicy)
			read(4, covered)
			Expect(lose(covered, true)).To(kept)
		})

		It("Should ignore a snapshot older than the last one", func() {
			c.Deliver(5, cover.ChangePolicy)
			read(5, covered)
			read(4, uncovered)
			Expect(lose(uncovered, true)).To(BeEmpty())
			Expect(lose(covered, true)).To(crossed)
		})
	})

	Describe("Forget", func() {
		It("Should drop a delete that waits, as the next set can be of another link",
			func() {
				Expect(lose(covered, true)).To(BeEmpty())
				c.Forget()
				Expect(read(4, covered)).To(BeFalse())
				Expect(deletes.All()).To(BeEmpty())
			},
		)

		It(
			"Should cover no channel until the next set, also of an older commit",
			func() {
				read(5, covered)
				c.Forget()
				Expect(lose(covered, true)).To(BeEmpty())
				Expect(read(4, covered)).To(BeTrue())
				Expect(deletes.All()).To(crossed)
			},
		)
	})

	Describe("ChangeCovered", func() {
		BeforeEach(func() {
			read(4, covered)
			c.Deliver(5, cover.ChangePolicy)
		})

		It(
			"Should keep there what was deleted before it, when a set read both",
			func() {
				Expect(lose(covered, true)).To(kept)
				c.Deliver(6, cover.ChangeCovered)
				Expect(read(6, covered)).To(BeFalse())
				Expect(deletes.All()).To(kept)
			},
		)

		It("Should let a delete cross that a set decides without it", func() {
			Expect(lose(covered, true)).To(kept)
			c.Deliver(6, cover.ChangeCovered)
			Expect(read(5, covered)).To(BeTrue())
		})

		It(
			"Should keep there what was deleted after it, until a set has read it",
			func() {
				c.Deliver(6, cover.ChangeCovered)
				Expect(lose(covered, true)).To(kept)
				Expect(read(5, covered)).To(BeFalse())
				Expect(read(6, uncovered)).To(BeFalse())
				Expect(deletes.All()).To(kept)
			},
		)

		It("Should let a delete cross that was made after it, once a set has read it",
			func() {
				c.Deliver(6, cover.ChangeCovered)
				Expect(lose(covered, true)).To(kept)
				Expect(read(5, covered)).To(BeFalse())
				Expect(read(6, covered)).To(BeTrue())
			},
		)

		It("Should not put the policies in doubt", func() {
			read(5, covered)
			c.Deliver(6, cover.ChangeCovered)
			Expect(lose(covered, true)).To(crossed)
		})
	})

	Describe("Deliver", func() {
		set7 := func() bool {
			return c.Set(cover.Policies{Seq: 7, Covered: set.New(covered)})
		}
		BeforeEach(func() {
			read(4, covered)
			c.Deliver(5, cover.ChangePolicy)
			Expect(lose(covered, true)).To(kept)
		})

		It("Should let what waited cross once it reaches the commit that a set read",
			func() {
				Expect(set7()).To(BeFalse())
				Expect(c.Deliver(6, cover.ChangeNone)).To(BeFalse())
				Expect(deletes.All()).To(kept)
				Expect(c.Deliver(7, cover.ChangeNone)).To(BeTrue())
				Expect(deletes.All()).To(HaveLen(2))
				Expect(c.Deliver(8, cover.ChangeNone)).To(BeFalse())
			},
		)

		DescribeTable("Should keep there what was deleted before a change that a set "+
			"read before its delivery", func(change cover.Change) {
			Expect(set7()).To(BeFalse())
			Expect(c.Deliver(7, change)).To(BeFalse())
			Expect(deletes.All()).To(kept)
		},
			Entry("of a policy", cover.ChangePolicy),
			Entry("of what the policies cover", cover.ChangeCovered),
		)
	})

	Describe("StartCopy", func() {
		It("Should return the ends of the losses before it", func() {
			Expect(lose(uncovered, true)).To(BeEmpty())
			Expect(c.StartCopy(set.New(uncovered))).To(Equal(
				map[channel.Key]telem.TimeStamp{uncovered: 5},
			))
			Expect(c.TakeEnds()).To(BeEmpty())
		})

		It("Should put each loss after it in the deletes, and keep it there", func() {
			read(4, covered)
			c.StartCopy(set.New(covered, uncovered))
			Expect(lose(uncovered, true)).To(kept)
			Expect(c.TakeEnds()).To(BeEmpty())
		})
	})

	Describe("StopCopy", func() {
		It("Should keep only the ends of the losses after it", func() {
			c.StartCopy(set.New(uncovered))
			c.StopCopy()
			Expect(lose(uncovered, true)).To(BeEmpty())
			Expect(c.TakeEnds()).To(HaveKey(uncovered))
		})
	})
})
