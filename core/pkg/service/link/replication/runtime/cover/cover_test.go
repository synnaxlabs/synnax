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
	crossed := HaveExactElements(HaveField("Kept", false))
	kept := HaveExactElements(HaveField("Kept", true))

	Describe("Lose", func() {
		BeforeEach(func() { c.Set(4, set.New(covered)) })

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
			c.Set(5, set.New(covered, unknown))
			Expect(c.Lose(unknown, tr, 5, true)).To(BeFalse())
			c.Set(6, set.New(covered))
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
			c.Set(4, set.New(covered))
			c.Doubt(5)
			Expect(lose(covered, true)).To(kept)
			c.Set(5, set.New(covered))
			Expect(lose(covered, true)).To(crossed)
		})

		It("Should change nothing once a set has read its commit", func() {
			c.Set(5, set.New(covered))
			c.Doubt(5)
			Expect(lose(covered, true)).To(crossed)
		})
	})

	Describe("Set", func() {
		It("Should let nothing cross before the first one", func() {
			Expect(lose(uncovered, true)).To(BeEmpty())
			c.Set(0, set.New(uncovered))
			Expect(lose(uncovered, true)).To(crossed)
		})

		It("Should not end the doubt of a commit that it did not read", func() {
			c.Doubt(5)
			c.Set(4, set.New(covered))
			Expect(lose(covered, true)).To(kept)
		})

		It("Should ignore a snapshot older than the last one", func() {
			c.Doubt(5)
			c.Set(5, set.New(covered))
			c.Set(4, set.New(uncovered))
			Expect(lose(uncovered, true)).To(BeEmpty())
			Expect(lose(covered, true)).To(crossed)
		})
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
			c.Set(4, set.New(covered))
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
