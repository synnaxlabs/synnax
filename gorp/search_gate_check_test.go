// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package gorp_test

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	. "github.com/synnaxlabs/gorp/testutil"
	"github.com/synnaxlabs/x/search"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the full-match gate of a search filter", func() {
	var (
		db    *gorp.DB
		idx   *gorp.SearchIndex[int32, indexedEntry]
		table *gorp.Table[int32, indexedEntry]
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(OpenGorpMsgpackDB())
		StartRun(db.Run)
		createIndexed(ctx, db, searchEntries...)
		idx = newTextIndex()
		table = DeferClose(openIndexedTable(ctx, db, idx))
	})
	refuse := func(ids ...int32) gorp.Filter[int32, indexedEntry] {
		return gorp.Match(func(_ gorp.Context, e *indexedEntry) (bool, error) {
			for _, id := range ids {
				if e.ID == id {
					return false, nil
				}
			}
			return true, nil
		})
	}

	It("Should keep a partial match that a commit makes a full match while the "+
		"other filters refuse every full match", func(ctx SpecContext) {
		armed := true
		renaming := gorp.Match(func(_ gorp.Context, e *indexedEntry) (bool, error) {
			if armed && e.ID == 1 {
				armed = false
				committed := make(chan struct{})
				go func() {
					defer GinkgoRecover()
					defer close(committed)
					createIndexed(ctx, db, indexedEntry{
						ID:       4,
						Name:     "pressure sensor gauge",
						Category: "analog",
					})
				}()
				Eventually(committed).Should(BeClosed())
				Expect(MustSucceed(idx.Search(ctx, db, search.Query[int32]{
					Term: "pressure sensor",
				})).Keys).To(ConsistOf(int32(1), int32(4)))
			}
			return e.ID != 1, nil
		})
		ids := retrieveIDs(ctx, db, table.NewRetrieve().
			Where(idx.Filter("pressure sensor")).
			Where(renaming))
		// Entry 4 matches some words in the snapshot that the retrieve reads, and
		// every word after the commit, so it is a match either way.
		Expect(ids).To(ContainElement(int32(4)))
	}, SpecTimeout(10*time.Second))

	DescribeTable("Should cut to the limit after the other filters",
		func(ctx SpecContext, limit int, refused []int32, expected []int32) {
			Expect(retrieveIDs(ctx, db, table.NewRetrieve().
				Where(idx.Filter("analog")).
				Where(refuse(refused...)).
				Limit(limit))).To(Equal(expected))
		},
		Entry("refused first full matches", 1, []int32{3, 1}, []int32{4}),
		Entry("refused first full match, limit 2", 2, []int32{3}, []int32{1, 4}),
		Entry("refused full match after the first kept", 2, []int32{1}, []int32{3, 4}),
		Entry("every full match refused", 2, []int32{1, 3, 4}, []int32{}),
	)
})
