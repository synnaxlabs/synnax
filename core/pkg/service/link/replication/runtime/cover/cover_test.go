// Copyright 2026 Synnax Labs, Inc.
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
	// read makes the policies cover keys, as of the commit with number seq.
	read := func(seq uint64, keys ...channel.Key) {
		c.Set(cover.Policies{Seq: seq, Covered: set.New(keys...)})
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
	})

	Describe("Doubt", func() {
		It("Should keep there what is deleted right after a policy changed", func() {
			read(4, covered)
			c.Doubt(5)
			Expect(lose(covered, true)).To(kept)
			read(5, covered)
			Expect(lose(covered, true)).To(crossed)
		})

		It("Should change nothing once a set has read its commit", func() {
			read(5, covered)
			c.Doubt(5)
			Expect(lose(covered, true)).To(crossed)
		})
	})

	Describe("Set", func() {
		It("Should let nothing cross before the first one", func() {
			Expect(lose(uncovered, true)).To(BeEmpty())
			read(0, uncovered)
			Expect(lose(uncovered, true)).To(crossed)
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
			c.Doubt(5)
			read(4, covered)
			Expect(lose(covered, true)).To(kept)
		})

		It("Should ignore a snapshot older than the last one", func() {
			c.Doubt(5)
			read(5, covered)
			read(4, uncovered)
			Expect(lose(uncovered, true)).To(BeEmpty())
			Expect(lose(covered, true)).To(crossed)
		})
	})

	Describe("Forget", func() {
		It(
			"Should cover no channel until the next set, also of an older commit",
			func() {
				read(5, covered)
				c.Forget()
				Expect(lose(covered, true)).To(BeEmpty())
				read(4, covered)
				Expect(lose(covered, true)).To(crossed)
			},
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
