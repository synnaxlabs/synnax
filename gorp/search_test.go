// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package gorp_test

import (
	"bytes"
	"context"
	"slices"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	. "github.com/synnaxlabs/gorp/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/search"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

func indexedText(
	e *indexedEntry,
) []string {
	return []string{e.Name, e.Category}
}

func newTextIndex() *gorp.SearchIndex[int32, *indexedEntry] {
	return gorp.NewSearchIndex("text", indexedText)
}

func createIndexed(ctx SpecContext, tx gorp.Tx, entries ...*indexedEntry) {
	GinkgoHelper()
	Expect(gorp.NewCreate[int32, *indexedEntry]().
		Entries(&entries).Exec(ctx, tx)).To(Succeed())
}

func retrieveIDs(
	ctx SpecContext,
	tx gorp.Tx,
	q gorp.Retrieve[int32, *indexedEntry],
) []int32 {
	GinkgoHelper()
	var res []*indexedEntry
	Expect(q.Entries(&res).Exec(ctx, tx)).To(Succeed())
	return idsOf(res)
}

// searchEntries index as follows: "pressure" matches 2 then 1, because 2 has fewer
// words; "sensor" matches 1 then 4; "analog" matches 3, then 1 and 4.
var searchEntries = []*indexedEntry{
	{ID: 1, Name: "pressure sensor", Category: "analog"},
	{ID: 2, Name: "pressure", Category: "digital"},
	{ID: 3, Name: "valve", Category: "analog"},
	{ID: 4, Name: "temperature sensor", Category: "analog"},
}

var _ = Describe("SearchIndex", func() {
	var (
		db    *gorp.DB
		idx   *gorp.SearchIndex[int32, *indexedEntry]
		table *gorp.Table[int32, *indexedEntry]
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(OpenGorpMsgpackDB())
		StartRun(db.Run)
		createIndexed(ctx, db, searchEntries...)
		idx = newTextIndex()
		table = DeferClose(openIndexedTable(ctx, db, idx))
	})

	stage := func(ctx SpecContext, tx gorp.Tx, entry *indexedEntry) {
		GinkgoHelper()
		Expect(table.NewCreate().Entry(entry).Exec(ctx, tx)).To(Succeed())
	}

	find := func(ctx SpecContext, tx gorp.Tx, term string) []int32 {
		GinkgoHelper()
		return MustSucceed(idx.Search(ctx, tx, search.Query[int32]{Term: term})).Keys
	}

	Describe("Name", func() {
		It("Should return the name of the index", func() {
			Expect(idx.Name()).To(Equal("text"))
		})
	})

	Describe("Search", func() {
		DescribeTable("Should rank the matches of every indexed text",
			func(ctx SpecContext, term string, expected []int32) {
				Expect(find(ctx, db, term)).To(Equal(expected))
			},
			Entry("an exact word", "pressure", []int32{2, 1}),
			Entry("a word of a second text", "analog", []int32{3, 1, 4}),
			Entry("every word of a term", "pressure analog", []int32{1}),
			Entry("a prefix", "temp", []int32{4}),
			Entry("a word within one edit", "valv", []int32{3}),
			Entry("no match", "flow", []int32{}),
		)

		DescribeTable("Should keep the closest matches up to the limit",
			func(ctx SpecContext, limit int, expected []int32) {
				Expect(
					MustSucceed(
						idx.Search(
							ctx,
							db,
							search.Query[int32]{Term: "analog", Limit: limit},
						),
					).Keys,
				).
					To(Equal(expected))
			},
			Entry("fewer than every match", 2, []int32{3, 1}),
			Entry("more than every match", 10, []int32{3, 1, 4}),
			Entry("every match", 0, []int32{3, 1, 4}),
		)

		It("Should index entries that a committed tx writes", func(ctx SpecContext) {
			Expect(table.NewCreate().
				Entry(&indexedEntry{ID: 5, Name: "flow meter"}).
				Exec(ctx, db)).To(Succeed())
			Expect(find(ctx, db, "flow")).To(Equal([]int32{5}))
			Expect(table.NewCreate().
				Entry(&indexedEntry{ID: 5, Name: "valve"}).
				Exec(ctx, db)).To(Succeed())
			Expect(find(ctx, db, "flow")).To(BeEmpty())
			Expect(table.NewDelete().
				Where(gorp.MatchKeys[int32, *indexedEntry](3)).
				Exec(ctx, db)).To(Succeed())
			Expect(find(ctx, db, "valve")).To(Equal([]int32{5}))
		})

		It("Should leave out keys before it picks full matches", func(ctx SpecContext) {
			Expect(MustSucceed(idx.Search(ctx, db, search.Query[int32]{
				Term:   "pressure digital",
				Except: func(key int32) bool { return key == 2 },
			})).Keys).To(Equal([]int32{1}))
		})

		It("Should panic when tx is nil", func(ctx SpecContext) {
			Expect(
				func() { MustSucceed(idx.Search(ctx, nil, search.Query[int32]{Term: "valve"})) },
			).
				To(PanicWith(ContainSubstring("nil transaction")))
		})

		Describe("Tx", func() {
			var tx gorp.Tx
			BeforeEach(func() { tx = DeferClose(db.OpenTx()) })

			It("Should show writes staged in tx only to tx", func(ctx SpecContext) {
				stage(ctx, tx, &indexedEntry{ID: 5, Name: "pressure"})
				Expect(table.NewDelete().
					Where(gorp.MatchKeys[int32, *indexedEntry](2)).
					Exec(ctx, tx)).To(Succeed())
				Expect(find(ctx, tx, "pressure")).To(Equal([]int32{5, 1}))
				Expect(find(ctx, db, "pressure")).To(Equal([]int32{2, 1}))
			})

			It("Should leave out staged and committed keys", func(ctx SpecContext) {
				stage(ctx, tx, &indexedEntry{
					ID: 5, Name: "pressure", Category: "digital",
				})
				Expect(MustSucceed(idx.Search(ctx, tx, search.Query[int32]{
					Term:   "pressure digital",
					Except: func(key int32) bool { return key == 2 || key == 5 },
				})).Keys).To(Equal([]int32{1}))
			})

			It("Should apply staged writes when tx commits", func(ctx SpecContext) {
				stage(ctx, tx, &indexedEntry{ID: 5, Name: "flow"})
				Expect(tx.Commit(ctx)).To(Succeed())
				Expect(find(ctx, db, "flow")).To(Equal([]int32{5}))
			})

			It("Should drop staged writes when tx closes", func(ctx SpecContext) {
				stage(ctx, tx, &indexedEntry{ID: 5, Name: "flow"})
				Expect(tx.Close()).To(Succeed())
				Expect(find(ctx, db, "flow")).To(BeEmpty())
			})
		})
	})

	Describe("Filter", func() {
		It("Should retrieve the matches closest match first", func(ctx SpecContext) {
			Expect(retrieveIDs(ctx, db, table.NewRetrieve().
				Where(idx.Filter("analog")))).To(Equal([]int32{3, 1, 4}))
		})

		DescribeTable("Should keep the closest matches within the limit",
			func(ctx SpecContext, limit int, expected []int32) {
				Expect(retrieveIDs(ctx, db, table.NewRetrieve().
					Where(idx.Filter("analog")).
					Limit(limit))).To(Equal(expected))
			},
			Entry("the closest match", 1, []int32{3}),
			Entry("the two closest matches", 2, []int32{3, 1}),
			Entry("a limit past the matches", 5, []int32{3, 1, 4}),
		)

		DescribeTable("Should keep the rank when keys narrow the matches",
			func(ctx SpecContext, limit int, expected []int32) {
				Expect(retrieveIDs(ctx, db, table.NewRetrieve().
					Where(gorp.MatchKeys[int32, *indexedEntry](4, 3, 2, 1)).
					Where(idx.Filter("sensor")).
					Limit(limit))).To(Equal(expected))
			},
			Entry("every match", 0, []int32{1, 4}),
			Entry("the closest match", 1, []int32{1}),
		)

		It("Should count the matches", func(ctx SpecContext) {
			Expect(table.NewRetrieve().
				Where(idx.Filter("sensor")).
				Count(ctx, db)).To(Equal(2))
		})

		It("Should see writes staged in the tx", func(ctx SpecContext) {
			tx := DeferClose(db.OpenTx())
			stage(ctx, tx, &indexedEntry{ID: 5, Name: "valve"})
			Expect(retrieveIDs(ctx, tx, table.NewRetrieve().
				Where(idx.Filter("valve")))).To(ConsistOf(int32(3), int32(5)))
		})

		DescribeTable(
			"Should compose with other filters",
			func(ctx SpecContext, filter func() gorp.Filter[int32, *indexedEntry],
				expected []int32,
			) {
				Expect(retrieveIDs(ctx, db, table.NewRetrieve().
					Where(filter()))).To(ConsistOf(expected))
			},
			Entry("And with a predicate", func() gorp.Filter[int32, *indexedEntry] {
				return gorp.And(idx.Filter("analog"), matchName("valve"))
			}, []int32{3}),
			Entry("Or with keys", func() gorp.Filter[int32, *indexedEntry] {
				return gorp.Or(
					idx.Filter("valve"),
					gorp.MatchKeys[int32, *indexedEntry](2),
				)
			}, []int32{2, 3}),
			Entry("Not", func() gorp.Filter[int32, *indexedEntry] {
				return gorp.Not(idx.Filter("analog"))
			}, []int32{2}),
			Entry("Or with a predicate inside And",
				func() gorp.Filter[int32, *indexedEntry] {
					return gorp.And(
						gorp.Or(idx.Filter("valve"), matchName("pressure")),
						gorp.MatchKeys[int32, *indexedEntry](1, 2, 3, 4),
					)
				}, []int32{2, 3}),
			Entry("Or with a full match", func() gorp.Filter[int32, *indexedEntry] {
				return gorp.Or(idx.Filter("pressure sensor"), matchName("valve"))
			}, []int32{1, 3}),
			Entry("Not with a full match", func() gorp.Filter[int32, *indexedEntry] {
				return gorp.Not(idx.Filter("pressure sensor"))
			}, []int32{2, 3, 4}),
			Entry(
				"Or with a full match inside And",
				func() gorp.Filter[int32, *indexedEntry] {
					return gorp.And(
						gorp.Or(idx.Filter("pressure sensor"), matchName("valve")),
						notID(1),
					)
				},
				[]int32{3},
			),
		)

		DescribeTable("Should keep the partial matches when the filters with a search "+
			"leave out every full match",
			func(
				ctx SpecContext,
				q func(gorp.Retrieve[int32, *indexedEntry]) gorp.Retrieve[int32, *indexedEntry],
				expected []int32,
			) {
				Expect(retrieveIDs(ctx, db, q(table.NewRetrieve()))).To(Equal(expected))
			},
			Entry("a predicate", func(
				r gorp.Retrieve[int32, *indexedEntry],
			) gorp.Retrieve[int32, *indexedEntry] {
				return r.Where(gorp.And(idx.Filter("pressure sensor"), notID(1)))
			}, []int32{2, 4}),
			Entry("keys", func(
				r gorp.Retrieve[int32, *indexedEntry],
			) gorp.Retrieve[int32, *indexedEntry] {
				return r.Where(gorp.And(
					idx.Filter("pressure sensor"),
					gorp.MatchKeys[int32, *indexedEntry](2, 3, 4),
				))
			}, []int32{2, 4}),
			Entry("a predicate added by a later Where", func(
				r gorp.Retrieve[int32, *indexedEntry],
			) gorp.Retrieve[int32, *indexedEntry] {
				return r.Where(gorp.MatchKeys[int32, *indexedEntry](1, 2, 3, 4)).
					Where(idx.Filter("pressure sensor")).
					Where(notID(1))
			}, []int32{2, 4}),
			Entry("a predicate within the limit", func(
				r gorp.Retrieve[int32, *indexedEntry],
			) gorp.Retrieve[int32, *indexedEntry] {
				return r.Where(idx.Filter("pressure sensor")).Where(notID(1)).Limit(1)
			}, []int32{2}),
			Entry("a predicate that keeps a full match", func(
				r gorp.Retrieve[int32, *indexedEntry],
			) gorp.Retrieve[int32, *indexedEntry] {
				return r.Where(idx.Filter("pressure sensor")).Where(notID(4))
			}, []int32{1}),
			Entry("a raw predicate", func(
				r gorp.Retrieve[int32, *indexedEntry],
			) gorp.Retrieve[int32, *indexedEntry] {
				return r.Where(idx.Filter("pressure sensor")).Where(
					gorp.MatchRaw[int32, *indexedEntry](
						func(_, value []byte) (bool, error) {
							return !bytes.Contains(
								value,
								[]byte("pressure sensor"),
							), nil
						},
					),
				)
			}, []int32{2, 4}),
			Entry("two searches, each checked against the other filters only", func(
				r gorp.Retrieve[int32, *indexedEntry],
			) gorp.Retrieve[int32, *indexedEntry] {
				return r.Where(gorp.And(
					idx.Filter("pressure sensor"),
					idx.Filter("analog"),
					notID(1),
				))
			}, []int32{4}),
			Entry("two searches with no other filter", func(
				r gorp.Retrieve[int32, *indexedEntry],
			) gorp.Retrieve[int32, *indexedEntry] {
				return r.Where(
					gorp.And(idx.Filter("pressure sensor"), idx.Filter("digital")),
				)
			}, []int32{}),
		)

		It("Should read the full matches for the other filters only up to the first "+
			"they keep", func(ctx SpecContext) {
			var checked []int32
			counted := gorp.Match(func(_ gorp.Context, e *indexedEntry) (bool, error) {
				checked = append(checked, e.ID)
				return true, nil
			})
			Expect(retrieveIDs(ctx, db, table.NewRetrieve().
				Where(idx.Filter("analog")).
				Where(counted).
				Limit(1))).To(Equal([]int32{3}))
			Expect(checked).To(Equal([]int32{3, 3}))
		})

		It("Should not keep a full match whose entry is gone", func(ctx SpecContext) {
			fullMatches := func() []int32 {
				GinkgoHelper()
				return MustSucceed(idx.Search(ctx, db, search.Query[int32]{
					Term: "pressure sensor",
				})).Keys
			}
			// A search waits for the index to load, so the raw delete below does not
			// race the load.
			Expect(fullMatches()).To(Equal([]int32{1}))
			var encoded []byte
			Expect(table.NewRetrieve().
				Where(gorp.MatchKeys[int32, *indexedEntry](1)).
				Where(gorp.MatchRaw[int32, *indexedEntry](func(key, _ []byte) (bool, error) {
					encoded = slices.Clone(key)
					return true, nil
				})).
				Exec(ctx, db)).To(Succeed())
			Expect(db.Delete(ctx, encoded)).To(Succeed())
			Expect(fullMatches()).To(Equal([]int32{1}))
			Expect(retrieveIDs(ctx, db, table.NewRetrieve().
				Where(idx.Filter("pressure sensor")).
				Where(notID(4)))).To(Equal([]int32{2}))
		})

		It("Should return the error of a filter that checks a full match",
			func(ctx SpecContext) {
				errCheck := errors.New("check failed")
				failing := gorp.Match(
					func(_ gorp.Context, e *indexedEntry) (bool, error) {
						if e.ID == 1 {
							return false, errCheck
						}
						return false, nil
					},
				)
				Expect(table.NewRetrieve().
					Where(idx.Filter("pressure sensor")).
					Where(failing).
					Exec(ctx, db)).To(MatchError(errCheck))
			},
		)

		It("Should let the other filters commit to and search the same index",
			func(ctx SpecContext) {
				var (
					armed  = true
					nested []int32
				)
				searching := gorp.Match(func(
					gctx gorp.Context,
					_ *indexedEntry,
				) (bool, error) {
					if !armed {
						return true, nil
					}
					armed = false
					committed := make(chan struct{})
					go func() {
						defer GinkgoRecover()
						defer close(committed)
						createIndexed(ctx, db, &indexedEntry{ID: 5, Name: "valve stem"})
					}()
					Eventually(committed).Should(BeClosed())
					res, err := idx.Search(gctx, db, search.Query[int32]{Term: "stem"})
					nested = res.Keys
					return true, err
				})
				Expect(retrieveIDs(ctx, db, table.NewRetrieve().
					Where(idx.Filter("pressure sensor")).
					Where(searching))).To(Equal([]int32{1}))
				Expect(nested).To(Equal([]int32{5}))
			},
			SpecTimeout(10*time.Second),
		)

		It("Should keep a partial match as Match read it when the other filters stage "+
			"a write that makes it full and refuse every full match",
			func(ctx SpecContext) {
				tx := DeferClose(db.OpenTx())
				stage(ctx, tx, &indexedEntry{ID: 5, Name: "valve"})
				armed := true
				renaming := gorp.Match(
					func(_ gorp.Context, e *indexedEntry) (bool, error) {
						if armed {
							armed = false
							stage(ctx, tx, &indexedEntry{
								ID:       4,
								Name:     "pressure sensor",
								Category: "analog",
							})
						}
						return e.ID != 1, nil
					},
				)
				Expect(retrieveIDs(ctx, tx, table.NewRetrieve().
					Where(idx.Filter("pressure sensor")).
					Where(renaming))).To(Equal([]int32{2, 4}))
			},
		)
	})

	Describe("Extend", func() {
		const term = "pressure port"
		var (
			asked []string
			read  gorp.Snapshot
		)
		// extended also matches the entry with ID 3, "valve", at "pressure port".
		extended := func() *gorp.SearchIndex[int32, *indexedEntry] {
			more := search.New[int32]()
			more.Set(3, term)
			return idx.Extend(func(
				_ context.Context,
				snap gorp.Snapshot,
				term string,
			) (search.Result[int32], error) {
				asked, read = append(asked, term), snap
				return more.Search(search.Query[int32]{Term: term}), nil
			})
		}
		BeforeEach(func() { asked, read = nil, nil })

		It("Should find the entries that only the other text matches in full", func(
			ctx SpecContext,
		) {
			Expect(find(ctx, db, term)).ToNot(ContainElement(int32(3)))
			Expect(MustSucceed(
				extended().Search(ctx, db, search.Query[int32]{Term: term}),
			).Keys).To(Equal([]int32{3}))
			Expect(retrieveIDs(ctx, db, table.NewRetrieve().
				Where(extended().Filter(term)))).To(Equal([]int32{3}))
			Expect(asked).To(Equal([]string{term, term}))
		})

		It(
			"Should keep the matches that the other filters refuse out of a filter",
			func(
				ctx SpecContext,
			) {
				Expect(retrieveIDs(ctx, db, table.NewRetrieve().
					Where(extended().Filter(term)).
					Where(notID(3)))).
					To(Equal(find(ctx, db, term)))
			},
		)

		It("Should leave the index it extends as it is", func(ctx SpecContext) {
			before := find(ctx, db, term)
			extended()
			Expect(find(ctx, db, term)).To(Equal(before))
			Expect(asked).To(BeEmpty())
		})

		It("Should pass the snapshot that the search reads", func(ctx SpecContext) {
			tx := DeferClose(db.OpenTx())
			MustSucceed(extended().Search(ctx, tx, search.Query[int32]{Term: term}))
			Expect(read).To(BeIdenticalTo(gorp.Snapshot(tx)))
			retrieveIDs(ctx, tx, table.NewRetrieve().Where(extended().Filter(term)))
			Expect(read).To(BeIdenticalTo(gorp.Snapshot(tx)))
		})

		It("Should return the error of the other text", func(ctx SpecContext) {
			failed := errors.New("no other text")
			failing := idx.Extend(func(
				context.Context, gorp.Snapshot, string,
			) (search.Result[int32], error) {
				return search.Result[int32]{}, failed
			})
			Expect(failing.Search(ctx, db, search.Query[int32]{Term: term})).Error().
				To(MatchError(failed))
			var res []*indexedEntry
			Expect(table.NewRetrieve().Where(failing.Filter(term)).Entries(&res).
				Exec(ctx, db)).To(MatchError(failed))
		})
	})

	Describe("Populate failure", func() {
		var (
			failing    *gorp.DB
			failed     *gorp.SearchIndex[int32, *indexedEntry]
			categories *gorp.LookupIndex[int32, *indexedEntry, string]
		)
		BeforeEach(func(ctx SpecContext) {
			failing = gorp.Wrap(
				&failOnceDB{DB: DeferClose(memkv.New()), err: errors.New("boom")},
				gorp.WithCodec(msgpack.Codec),
			)
			StartRun(failing.Run)
			createIndexed(ctx, failing, searchEntries...)
			failed = newTextIndex()
			categories = gorp.NewLookupIndex(
				"category", func(e *indexedEntry) string { return e.Category },
			)
			DeferClose(openIndexedTable(ctx, failing, categories, failed))
			Expect(categories.Get(ctx, nil, "x")).Error().
				To(matchIndexInvalid())
		})

		It("Should fail a search", func(ctx SpecContext) {
			Expect(
				failed.Search(ctx, failing, search.Query[int32]{Term: "analog"}),
			).Error().To(matchIndexInvalid())
		})

		DescribeTable(
			"Should fail a retrieve that filters on the index",
			func(ctx SpecContext, filter func() gorp.Filter[int32, *indexedEntry]) {
				var got []*indexedEntry
				Expect(gorp.NewRetrieve[int32, *indexedEntry]().
					Where(filter()).
					Entries(&got).
					Exec(ctx, failing)).To(matchIndexInvalid())
			},
			Entry("alone", func() gorp.Filter[int32, *indexedEntry] {
				return failed.Filter("analog")
			}),
			Entry("under And", func() gorp.Filter[int32, *indexedEntry] {
				return gorp.And(failed.Filter("sensor"), categories.Filter("analog"))
			}),
			Entry("under Or", func() gorp.Filter[int32, *indexedEntry] {
				return gorp.Or(failed.Filter("valve"), categories.Filter("digital"))
			}),
		)
	})
})

func notID(id int32) gorp.Filter[int32, *indexedEntry] {
	return gorp.Match(func(_ gorp.Context, e *indexedEntry) (bool, error) {
		return e.ID != id, nil
	})
}

func matchName(name string) gorp.Filter[int32, *indexedEntry] {
	return gorp.Match(func(_ gorp.Context, e *indexedEntry) (bool, error) {
		return e.Name == name, nil
	})
}

var _ = Describe("NewWeightedSearchIndex", func() {
	// A plain index ranks 1 first, since 1 holds fewer words. A weighted index ranks 2
	// first, since 2 holds "analog" in its name.
	entries := []*indexedEntry{
		{ID: 1, Name: "pressure", Category: "analog"},
		{ID: 2, Name: "analog input", Category: "digital"},
	}
	weighted := func() *gorp.SearchIndex[int32, *indexedEntry] {
		return gorp.NewWeightedSearchIndex(
			"text",
			func(e *indexedEntry) []string { return []string{e.Name} },
			func(e *indexedEntry) []string { return []string{e.Category} },
		)
	}
	find := func(
		ctx SpecContext,
		idx *gorp.SearchIndex[int32, *indexedEntry],
		tx gorp.Tx,
	) []int32 {
		GinkgoHelper()
		return MustSucceed(
			idx.Search(ctx, tx, search.Query[int32]{Term: "analog"}),
		).Keys
	}

	It("Should rank a match in the text above a match in the secondary text", func(
		ctx SpecContext,
	) {
		db := DeferClose(OpenGorpMsgpackDB())
		StartRun(db.Run)
		createIndexed(ctx, db, entries...)
		idx := weighted()
		DeferClose(openIndexedTable(ctx, db, idx))
		Expect(find(ctx, idx, db)).To(Equal([]int32{2, 1}))
	})

	It("Should rank the writes staged in a tx the same way", func(ctx SpecContext) {
		db := DeferClose(OpenGorpMsgpackDB())
		StartRun(db.Run)
		idx := weighted()
		table := DeferClose(openIndexedTable(ctx, db, idx))
		tx := db.OpenTx()
		defer func() { Expect(tx.Close()).To(Succeed()) }()
		staged := entries
		Expect(table.NewCreate().Entries(&staged).Exec(ctx, tx)).To(Succeed())
		Expect(find(ctx, idx, tx)).To(Equal([]int32{2, 1}))
	})

	// For "pressure sensor", 1 matches every word in its name and 2 in its category,
	// and 3 matches one word in its name.
	DescribeTable(
		"Should keep what Search keeps without the full matches that the "+
			"other filters refuse",
		func(ctx SpecContext, other gorp.Filter[int32, *indexedEntry], expected []int32) {
			db := DeferClose(OpenGorpMsgpackDB())
			StartRun(db.Run)
			createIndexed(ctx, db,
				&indexedEntry{ID: 1, Name: "pressure sensor"},
				&indexedEntry{ID: 2, Name: "valve", Category: "pressure sensor"},
				&indexedEntry{ID: 3, Name: "pressure", Category: "digital"},
			)
			idx := weighted()
			table := DeferClose(openIndexedTable(ctx, db, idx))
			Expect(retrieveIDs(ctx, db, table.NewRetrieve().
				Where(idx.Filter("pressure sensor")).
				Where(other))).To(Equal(expected))
		},
		Entry("none", notID(0), []int32{1, 2}),
		Entry("the name match", notID(1), []int32{3, 2}),
		Entry("the category match", notID(2), []int32{1}),
	)
})
