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
	"bytes"
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

// closeFailingDB is a kv.DB whose iterators return err when they close.
type closeFailingDB struct {
	kv.DB
	err error
}

func (d closeFailingDB) OpenIterator(opts kv.IteratorOptions) (kv.Iterator, error) {
	iter, err := d.DB.OpenIterator(opts)
	if err != nil {
		return nil, err
	}
	return closeFailingIterator{Iterator: iter, err: d.err}, nil
}

type closeFailingIterator struct {
	kv.Iterator
	err error
}

func (i closeFailingIterator) Close() error {
	if err := i.Iterator.Close(); err != nil {
		return err
	}
	return i.err
}

// reshapedEntry is stored under the table of entry in a shape entry cannot decode.
type reshapedEntry struct {
	ID   int32
	Data []float64
}

func (e reshapedEntry) GorpKey() int32 { return e.ID }

func (reshapedEntry) CustomTypeName() string { return "entry" }

var _ = Describe("Retrieve", func() {
	var (
		entries []entry
		tx      gorp.Tx
	)
	BeforeEach(func(ctx SpecContext) {
		tx = DeferClose(db.OpenTx())
		entries = make([]entry, 10)
		for i := range 10 {
			entries[i] = entry{ID: int32(i), Data: "data"}
		}
		Expect(
			gorp.NewCreate[int32, entry]().Entries(&entries).Exec(ctx, tx),
		).To(Succeed())
	})

	DescribeTable(
		"Should panic on a nil snapshot",
		func(
			ctx SpecContext,
			run func(context.Context, gorp.Retrieve[int32, entry]) error,
		) {
			Expect(func() {
				Expect(run(ctx, gorp.NewRetrieve[int32, entry]())).To(Succeed())
			}).To(PanicWith(ContainSubstring("nil transaction")))
		},
		Entry("Exec", func(ctx context.Context, r gorp.Retrieve[int32, entry]) error {
			return r.Exec(ctx, nil)
		}),
		Entry("Count", func(ctx context.Context, r gorp.Retrieve[int32, entry]) error {
			_, err := r.Count(ctx, nil)
			return err
		}),
		Entry("Exists", func(ctx context.Context, r gorp.Retrieve[int32, entry]) error {
			_, err := r.Exists(ctx, nil)
			return err
		}),
	)

	Describe("Query State", func() {
		Describe("HasLimit", func() {
			It("Should return false when no limit is set", func() {
				q := gorp.NewRetrieve[int32, entry]()
				Expect(q.HasLimit()).To(BeFalse())
			})
			It("Should return true when a limit is set", func() {
				q := gorp.NewRetrieve[int32, entry]().Limit(10)
				Expect(q.HasLimit()).To(BeTrue())
			})
		})

		Describe("HasFilterKeys", func() {
			It("Should return false when no keys are set", func() {
				q := gorp.NewRetrieve[int32, entry]()
				Expect(q.HasFilterKeys()).To(BeFalse())
			})
			It("Should return true when keys are set", func() {
				q := gorp.NewRetrieve[int32, entry]().Where(gorp.MatchKeys[int32, entry](1, 2, 3))
				Expect(q.HasFilterKeys()).To(BeTrue())
			})
		})

		Describe("GetFilterKeys", func() {
			It("Should return nil when no keys are set", func() {
				q := gorp.NewRetrieve[int32, entry]()
				Expect(q.GetFilterKeys()).To(BeNil())
			})
			It("Should return the keys when set", func() {
				q := gorp.NewRetrieve[int32, entry]().Where(gorp.MatchKeys[int32, entry](1, 2, 3))
				Expect(q.GetFilterKeys()).To(Equal([]int32{1, 2, 3}))
			})
		})

		Describe("IsBareKeys", func() {
			It("Should return false when no keys are set", func() {
				q := gorp.NewRetrieve[int32, entry]()
				Expect(q.IsBareKeys()).To(BeFalse())
			})
			It("Should return true when only keys are set", func() {
				q := gorp.NewRetrieve[int32, entry]().
					Where(gorp.MatchKeys[int32, entry](1, 2))
				Expect(q.IsBareKeys()).To(BeTrue())
			})
			It("Should return false when a filter narrows the keys", func() {
				q := gorp.NewRetrieve[int32, entry]().
					Where(gorp.MatchKeys[int32, entry](1, 2)).
					Where(gorp.Match(func(_ gorp.Context, _ *entry) (bool, error) {
						return true, nil
					}))
				Expect(q.IsBareKeys()).To(BeFalse())
			})
		})

		Describe("HasPrefix", func() {
			It("Should return false when no prefix is set", func() {
				q := gorp.NewRetrieve[int32, entry]()
				Expect(q.HasPrefix()).To(BeFalse())
			})
			It("Should return true when a prefix is set", func() {
				q := gorp.NewRetrieve[int32, entry]().WherePrefix([]byte("a"))
				Expect(q.HasPrefix()).To(BeTrue())
			})
		})

		Describe("GetEntries", func() {
			It("Should return an empty entries when none are bound", func() {
				q := gorp.NewRetrieve[int32, entry]()
				Expect(q.GetEntries().All()).To(BeEmpty())
			})
			It("Should return bound entries", func() {
				var res []entry
				q := gorp.NewRetrieve[int32, entry]().Entries(&res)
				Expect(q.GetEntries()).ToNot(BeNil())
			})
		})
	})

	Describe("WhereKeys", func() {
		Context("Multiple Entries", func() {
			It("Should retrieve the entry by key", func(ctx SpecContext) {
				var res []entry
				Expect(gorp.NewRetrieve[int32, entry]().
					Where(gorp.MatchKeys[int32, entry](entries[0].GorpKey())).
					Entries(&res).
					Exec(ctx, tx)).To(Succeed())
				Expect(res).To(Equal([]entry{entries[0]}))
			})
			It(
				"Should return a query.ErrNotFound error if ANY key is not found",
				func(ctx SpecContext) {
					var res []entry
					Expect(gorp.NewRetrieve[int32, entry]().
						Where(gorp.MatchKeys[int32, entry](entries[0].GorpKey(), 444444)).
						Entries(&res).
						Exec(ctx, tx)).To(MatchError(query.ErrNotFound))
					By("Returning the correct error")
					By("Still retrieving as many entries as possible")
					Expect(res).To(HaveLen(1))
				},
			)
			It(
				"Should still retrieve all possible entries even if some are not found",
				func(ctx SpecContext) {
					var res []entry
					Expect(gorp.NewRetrieve[int32, entry]().
						Where(gorp.MatchKeys[int32, entry](44444, entries[0].GorpKey(), entries[1].GorpKey())).
						Entries(&res).
						Exec(ctx, tx)).To(MatchError(query.ErrNotFound))
					Expect(res).To(Equal(entries[:2]))
				},
			)
			It("Should retrieve a repeated key once", func(ctx SpecContext) {
				var res []entry
				Expect(gorp.NewRetrieve[int32, entry]().
					Where(gorp.MatchKeys[int32, entry](
						entries[1].GorpKey(),
						entries[0].GorpKey(),
						entries[1].GorpKey(),
					)).
					Entries(&res).
					Exec(ctx, tx)).To(Succeed())
				Expect(res).To(Equal([]entry{entries[1], entries[0]}))
			})
			Describe("Exists", func() {
				It(
					"Should return true if ALL keys have matching entries",
					func(ctx SpecContext) {
						Expect(gorp.NewRetrieve[int32, entry]().
							Where(gorp.MatchKeys[int32, entry](entries[0].GorpKey(), entries[1].GorpKey())).
							Exists(ctx, tx)).To(BeTrue())
					},
				)
				It(
					"Should return false if ANY key has no matching entry",
					func(ctx SpecContext) {
						Expect(gorp.NewRetrieve[int32, entry]().
							Where(gorp.MatchKeys[int32, entry](entries[0].GorpKey(), 444444)).
							Exists(ctx, tx)).To(BeFalse())
					},
				)
				It(
					"Should find an entry stored in a shape that does not decode",
					func(ctx SpecContext) {
						reshaped := reshapedEntry{ID: 555555, Data: []float64{1}}
						Expect(gorp.NewCreate[int32, reshapedEntry]().
							Entry(&reshaped).
							Exec(ctx, tx)).To(Succeed())
						var res entry
						Expect(gorp.NewRetrieve[int32, entry]().
							Where(gorp.MatchKeys[int32, entry](reshaped.ID)).
							Entry(&res).
							Exec(ctx, tx),
						).To(MatchError(ContainSubstring("failed to decode")))
						Expect(gorp.NewRetrieve[int32, entry]().
							Where(gorp.MatchKeys[int32, entry](reshaped.ID)).
							Exists(ctx, tx)).To(BeTrue())
					},
				)
			})
		})

		Context("Composed with another filter", func() {
			// When MatchKeys is layered with another filter (Match, MatchRaw,
			// WherePrefix, etc.), Exec treats missing keys as empty slots rather than
			// failing with ErrNotFound.
			DescribeTable(
				"Should NOT return ErrNotFound when MatchKeys is combined with a filter and some keys are missing",
				func(ctx SpecContext, build func() gorp.Retrieve[int32, entry], wantIndices []int) {
					var res []entry
					Expect(build().Entries(&res).Exec(ctx, tx)).To(Succeed())
					want := make([]entry, len(wantIndices))
					for i, idx := range wantIndices {
						want[i] = entries[idx]
					}
					Expect(res).To(Equal(want))
				},
				Entry(
					"Match filter passes every key",
					func() gorp.Retrieve[int32, entry] {
						return gorp.NewRetrieve[int32, entry]().
							Where(gorp.MatchKeys[int32, entry](entries[0].GorpKey(), entries[1].GorpKey(), 444444)).
							Where(gorp.Match(func(_ gorp.Context, _ *entry) (bool, error) { return true, nil }))
					},
					[]int{0, 1},
				),
				Entry(
					"Match filter further narrows the bound",
					func() gorp.Retrieve[int32, entry] {
						return gorp.NewRetrieve[int32, entry]().
							Where(gorp.MatchKeys[int32, entry](entries[0].GorpKey(), entries[1].GorpKey(), 444444)).
							Where(gorp.Match(func(_ gorp.Context, e *entry) (bool, error) { return e.ID == entries[1].ID, nil }))
					},
					[]int{1},
				),
				Entry(
					"MatchRaw filter passes every key",
					func() gorp.Retrieve[int32, entry] {
						return gorp.NewRetrieve[int32, entry]().
							Where(gorp.MatchKeys[int32, entry](entries[0].GorpKey(), 444444)).
							WhereRaw(func(_, _ []byte) (bool, error) { return true, nil })
					},
					[]int{0},
				),
			)

			It(
				"Should still return ErrNotFound when a single-entry bound query has no matches",
				func(ctx SpecContext) {
					Expect(gorp.NewRetrieve[int32, entry]().
						Where(gorp.MatchKeys[int32, entry](entries[0].GorpKey(), 444444)).
						Where(gorp.Match(func(_ gorp.Context, _ *entry) (bool, error) { return false, nil })).
						Entry(&entry{}).
						Exec(ctx, tx)).To(MatchError(query.ErrNotFound))
				},
			)
		})

		Context("SkipMissingKeys", func() {
			DescribeTable(
				"Should skip a missing key instead of returning ErrNotFound",
				func(ctx SpecContext, build func() gorp.Filter[int32, entry]) {
					var res []entry
					Expect(gorp.NewRetrieve[int32, entry]().
						Where(build()).
						SkipMissingKeys().
						Entries(&res).
						Exec(ctx, tx)).To(Succeed())
					Expect(res).To(ConsistOf(entries[:2]))
				},
				Entry("for keys", func() gorp.Filter[int32, entry] {
					return gorp.MatchKeys[int32, entry](
						entries[0].GorpKey(),
						444444,
						entries[1].GorpKey(),
					)
				}),
				Entry("for keys under And", func() gorp.Filter[int32, entry] {
					return gorp.And(gorp.MatchKeys[int32, entry](
						entries[0].GorpKey(),
						entries[1].GorpKey(),
						444444,
					))
				}),
				Entry("for keys under Or", func() gorp.Filter[int32, entry] {
					return gorp.Or(
						gorp.MatchKeys[int32, entry](entries[0].GorpKey(), 444444),
						gorp.MatchKeys[int32, entry](entries[1].GorpKey()),
					)
				}),
			)

			It("Should return ErrNotFound for a missing single entry", func(
				ctx SpecContext,
			) {
				var res entry
				Expect(gorp.NewRetrieve[int32, entry]().
					Where(gorp.MatchKeys[int32, entry](444444)).
					SkipMissingKeys().
					Entry(&res).
					Exec(ctx, tx)).To(MatchError(query.ErrNotFound))
			})

			It("Should report that a match exists when any key has an entry", func(
				ctx SpecContext,
			) {
				Expect(gorp.NewRetrieve[int32, entry]().
					Where(gorp.MatchKeys[int32, entry](entries[0].GorpKey(), 444444)).
					SkipMissingKeys().
					Exists(ctx, tx)).To(BeTrue())
			})

			It("Should return ErrNotFound for a missing key when unset", func(
				ctx SpecContext,
			) {
				var res []entry
				Expect(gorp.NewRetrieve[int32, entry]().
					Where(gorp.Or(
						gorp.MatchKeys[int32, entry](entries[0].GorpKey(), 444444),
						gorp.MatchKeys[int32, entry](entries[1].GorpKey()),
					)).
					Entries(&res).
					Exec(ctx, tx)).To(MatchError(query.ErrNotFound))
			})
		})

		Context("Single Entry", func() {
			It("Should retrieve the entry by key", func(ctx SpecContext) {
				res := &entry{}
				Expect(gorp.NewRetrieve[int32, entry]().
					Where(gorp.MatchKeys[int32, entry](entries[0].GorpKey())).
					Entry(res).
					Exec(ctx, tx)).To(Succeed())
				Expect(res).To(Equal(&entries[0]))
			})
			It("Should allow for a nil entry to be provided", func(ctx SpecContext) {
				var res *entry
				Expect(gorp.NewRetrieve[int32, entry]().
					Where(gorp.MatchKeys[int32, entry](entries[0].GorpKey())).
					Entry(res).
					Exec(ctx, tx)).To(Succeed())
			})
			It(
				"Should return a query.ErrNotFound error if the key is not found",
				func(ctx SpecContext) {
					Expect(gorp.NewRetrieve[int32, entry]().
						Where(gorp.MatchKeys[int32, entry](444444)).
						Entry(&entry{}).
						Exec(ctx, tx)).Error().To(MatchError(query.ErrNotFound))
				},
			)
			It(
				"Should return a query.ErrNotFound error if the where clause matches no entry",
				func(ctx SpecContext) {
					Expect(gorp.NewRetrieve[int32, entry]().
						Where(gorp.Match(func(_ gorp.Context, e *entry) (bool, error) { return e.ID == 241241, nil })).
						Entry(&entry{}).
						Exec(ctx, tx)).To(MatchError(query.ErrNotFound))
				},
			)
			Describe("exists", func() {
				It(
					"Should return true if the key has a matching entry",
					func(ctx SpecContext) {
						Expect(gorp.NewRetrieve[int32, entry]().
							Where(gorp.MatchKeys[int32, entry](entries[0].GorpKey())).
							Exists(ctx, tx)).To(BeTrue())
					},
				)
				It(
					"Should return false if the key has no matching entry",
					func(ctx SpecContext) {
						Expect(gorp.NewRetrieve[int32, entry]().
							Where(gorp.MatchKeys[int32, entry](444444)).
							Exists(ctx, tx)).To(BeFalse())
					},
				)
			})
		})
	})

	Describe("WherePrefix", func() {
		Context("With byte-slice keys", func() {
			It("Should retrieve a single entry by exact prefix", func(ctx SpecContext) {
				r := prefixEntry{ID: 123, Data: "data"}
				r2 := prefixEntry{ID: 456, Data: "data"}
				Expect(
					gorp.NewCreate[string, prefixEntry]().Entry(&r).Exec(ctx, tx),
				).To(Succeed())
				Expect(
					gorp.NewCreate[string, prefixEntry]().Entry(&r2).Exec(ctx, tx),
				).To(Succeed())
				var res []prefixEntry
				Expect(gorp.NewRetrieve[string, prefixEntry]().
					WherePrefix([]byte("prefix-123")).
					Entries(&res).
					Exec(ctx, tx),
				).To(Succeed())
				Expect(res).To(Equal([]prefixEntry{r}))
			})

			It(
				"Should retrieve multiple entries matching a common prefix",
				func(ctx SpecContext) {
					r1 := prefixEntry{ID: 100, Data: "first"}
					r2 := prefixEntry{ID: 101, Data: "second"}
					r3 := prefixEntry{ID: 200, Data: "third"}
					Expect(
						gorp.NewCreate[string, prefixEntry]().Entry(&r1).Exec(ctx, tx),
					).To(Succeed())
					Expect(
						gorp.NewCreate[string, prefixEntry]().Entry(&r2).Exec(ctx, tx),
					).To(Succeed())
					Expect(
						gorp.NewCreate[string, prefixEntry]().Entry(&r3).Exec(ctx, tx),
					).To(Succeed())
					var res []prefixEntry
					Expect(gorp.NewRetrieve[string, prefixEntry]().
						WherePrefix([]byte("prefix-10")).
						Entries(&res).
						Exec(ctx, tx),
					).To(Succeed())
					Expect(res).To(HaveLen(2))
				},
			)

			It(
				"Should return empty results when prefix doesn't match any entries",
				func(ctx SpecContext) {
					r := prefixEntry{ID: 123, Data: "data"}
					Expect(
						gorp.NewCreate[string, prefixEntry]().Entry(&r).Exec(ctx, tx),
					).To(Succeed())
					var res []prefixEntry
					Expect(gorp.NewRetrieve[string, prefixEntry]().
						WherePrefix([]byte("nonexistent-")).
						Entries(&res).
						Exec(ctx, tx),
					).To(Succeed())
					Expect(res).To(BeEmpty())
				},
			)

			It(
				"Should retrieve all entries with common base prefix",
				func(ctx SpecContext) {
					r1 := prefixEntry{ID: 1, Data: "one"}
					r2 := prefixEntry{ID: 2, Data: "two"}
					Expect(
						gorp.NewCreate[string, prefixEntry]().Entry(&r1).Exec(ctx, tx),
					).To(Succeed())
					Expect(
						gorp.NewCreate[string, prefixEntry]().Entry(&r2).Exec(ctx, tx),
					).To(Succeed())
					var res []prefixEntry
					Expect(gorp.NewRetrieve[string, prefixEntry]().
						WherePrefix([]byte("prefix-")).
						Entries(&res).
						Exec(ctx, tx),
					).To(Succeed())
					Expect(res).To(HaveLen(2))
				},
			)

			It(
				"Should return nothing when the cursor sorts past the prefix",
				func(ctx SpecContext) {
					es := []prefixEntry{{ID: 1, Data: "a"}, {ID: 2, Data: "b"}}
					Expect(
						gorp.NewCreate[string, prefixEntry]().Entries(&es).
							Exec(ctx, tx),
					).To(Succeed())
					var res []prefixEntry
					Expect(gorp.NewRetrieve[string, prefixEntry]().
						WherePrefix([]byte("prefix-1")).
						After("prefix-2").
						Entries(&res).
						Exec(ctx, tx),
					).To(Succeed())
					Expect(res).To(BeEmpty())
				},
			)
		})
	})

	Describe("Where", func() {
		It("Should retrieve the entry by a filter parameter", func(ctx SpecContext) {
			var res []entry
			Expect(gorp.NewRetrieve[int32, entry]().
				Entries(&res).
				Where(gorp.Match(func(_ gorp.Context, e *entry) (bool, error) { return e.ID == entries[1].ID, nil })).
				Exec(ctx, tx),
			).To(Succeed())
			Expect(res).To(Equal([]entry{entries[1]}))
		})
		It("Should AND multiple Where calls together", func(ctx SpecContext) {
			var res []entry
			Expect(gorp.NewRetrieve[int32, entry]().
				Entries(&res).
				Where(gorp.Match(func(_ gorp.Context, e *entry) (bool, error) { return e.ID < 5, nil })).
				Where(gorp.Match(func(_ gorp.Context, e *entry) (bool, error) { return e.ID > 2, nil })).
				Exec(ctx, tx),
			).To(Succeed())
			Expect(res).To(Equal([]entry{entries[3], entries[4]}))
		})
		It("Should support Or combinator", func(ctx SpecContext) {
			var res []entry
			Expect(gorp.NewRetrieve[int32, entry]().
				Entries(&res).
				Where(gorp.Or(
					gorp.Match(
						func(_ gorp.Context, e *entry) (bool, error) { return e.ID == entries[1].ID, nil },
					),
					gorp.Match(
						func(_ gorp.Context, e *entry) (bool, error) { return e.ID == entries[2].ID, nil },
					),
				)).
				Exec(ctx, tx),
			).To(Succeed())
			Expect(res).To(Equal([]entry{entries[1], entries[2]}))
		})
		It("Should support Not combinator", func(ctx SpecContext) {
			var res []entry
			Expect(gorp.NewRetrieve[int32, entry]().
				Entries(&res).
				Where(gorp.Not(
					gorp.Match(
						func(_ gorp.Context, e *entry) (bool, error) { return e.ID >= 5, nil },
					),
				)).
				Exec(ctx, tx),
			).To(Succeed())
			Expect(res).To(HaveLen(5))
			for _, e := range res {
				Expect(e.ID).To(BeNumerically("<", 5))
			}
		})
		It("Should support nested And(Or(...), Or(...))", func(ctx SpecContext) {
			var res []entry
			Expect(gorp.NewRetrieve[int32, entry]().
				Entries(&res).
				Where(gorp.And(
					gorp.Or(
						gorp.Match(
							func(_ gorp.Context, e *entry) (bool, error) { return e.ID == 1, nil },
						),
						gorp.Match(
							func(_ gorp.Context, e *entry) (bool, error) { return e.ID == 2, nil },
						),
						gorp.Match(
							func(_ gorp.Context, e *entry) (bool, error) { return e.ID == 3, nil },
						),
					),
					gorp.Or(
						gorp.Match(
							func(_ gorp.Context, e *entry) (bool, error) { return e.ID == 2, nil },
						),
						gorp.Match(
							func(_ gorp.Context, e *entry) (bool, error) { return e.ID == 3, nil },
						),
						gorp.Match(
							func(_ gorp.Context, e *entry) (bool, error) { return e.ID == 4, nil },
						),
					),
				)).
				Exec(ctx, tx),
			).To(Succeed())
			Expect(res).To(Equal([]entry{entries[2], entries[3]}))
		})
		It(
			"Should NOT return a query.NamesNotFound error if no entries are found",
			func(ctx SpecContext) {
				var res []entry
				Expect(gorp.NewRetrieve[int32, entry]().
					Entries(&res).
					Where(gorp.Match(func(_ gorp.Context, e *entry) (bool, error) { return e.ID == 444444, nil })).
					Exec(ctx, tx),
				).To(Succeed())
				Expect(res).To(BeEmpty())
			},
		)
		Describe("exists", func() {
			It("Should return true if ANY entries exist", func(ctx SpecContext) {
				Expect(gorp.NewRetrieve[int32, entry]().
					Where(gorp.Or(
						gorp.Match(
							func(_ gorp.Context, e *entry) (bool, error) { return e.ID == entries[1].ID, nil },
						),
						gorp.Match(
							func(_ gorp.Context, e *entry) (bool, error) { return e.ID == 44444, nil },
						),
					)).
					Exists(ctx, tx)).To(BeTrue())
			})
			It("Should stop scanning at the first match", func(ctx SpecContext) {
				matched := 0
				Expect(gorp.NewRetrieve[int32, entry]().
					Where(gorp.Match(func(gorp.Context, *entry) (bool, error) {
						matched++
						return true, nil
					})).
					Exists(ctx, tx)).To(BeTrue())
				Expect(matched).To(Equal(1))
			})
			It(
				"Should return false if ALL entries do not exist",
				func(ctx SpecContext) {
					Expect(gorp.NewRetrieve[int32, entry]().
						Where(gorp.Or(
							gorp.Match(
								func(_ gorp.Context, e *entry) (bool, error) { return e.ID == 444444, nil },
							),
							gorp.Match(
								func(_ gorp.Context, e *entry) (bool, error) { return e.ID == 44444, nil },
							),
						)).
						Exists(ctx, tx)).To(BeFalse())
				},
			)
		})
		Describe("Limit", func() {
			It("Should limit the number of entries returned", func(ctx SpecContext) {
				toCreate := 100
				entries := make([]entry, toCreate)
				for i := range toCreate {
					entries[i] = entry{ID: int32(i), Data: "data"}
				}
				Expect(
					gorp.NewCreate[int32, entry]().Entries(&entries).Exec(ctx, tx),
				).To(Succeed())
				var res []entry
				Expect(gorp.NewRetrieve[int32, entry]().
					Entries(&res).
					Limit(10).
					Exec(ctx, tx),
				).To(Succeed())
				Expect(res).To(HaveLen(10))
			})
			It("Should stop scanning a filter at the limit", func(ctx SpecContext) {
				matched := 0
				var res []entry
				Expect(gorp.NewRetrieve[int32, entry]().
					Entries(&res).
					Where(gorp.Match(func(gorp.Context, *entry) (bool, error) {
						matched++
						return true, nil
					})).
					Limit(1).
					Exec(ctx, tx),
				).To(Succeed())
				Expect(res).To(Equal(entries[:1]))
				Expect(matched).To(Equal(1))
			})
		})
		Describe("Limit with keys", func() {
			It(
				"Should stop decoding keyed entries at the limit",
				func(ctx SpecContext) {
					codec := &decodeCountingCodec{Codec: msgpack.Codec}
					counting := DeferClose(
						gorp.Wrap(memkv.New(), gorp.WithCodec(codec)),
					)
					Expect(gorp.NewCreate[int32, entry]().
						Entries(&entries).Exec(ctx, counting)).To(Succeed())
					codec.decodeCount = 0
					var res []entry
					Expect(gorp.NewRetrieve[int32, entry]().
						Entries(&res).
						Where(gorp.And(gorp.MatchKeys[int32, entry](1, 2, 3, 4, 5), idGT(1))).
						Limit(2).
						Exec(ctx, counting)).To(Succeed())
					Expect(res).To(Equal([]entry{entries[2], entries[3]}))
					Expect(codec.decodeCount).To(Equal(3))
				},
			)

			It("Should report every missing bare key past the limit",
				func(ctx SpecContext) {
					var res []entry
					Expect(gorp.NewRetrieve[int32, entry]().
						Entries(&res).
						Where(gorp.MatchKeys[int32, entry](1, 2, 44)).
						Limit(1).
						Exec(ctx, tx)).To(MatchError(query.ErrNotFound))
					Expect(res).To(Equal([]entry{entries[1]}))
				})
		})

		Describe("After", func() {
			BeforeEach(func(ctx SpecContext) {
				more := make([]entry, 300)
				for i := range more {
					more[i] = entry{ID: int32(1000 + i), Data: "data"}
				}
				Expect(
					gorp.NewCreate[int32, entry]().Entries(&more).Exec(ctx, tx),
				).To(Succeed())
			})

			It("Should start a scan strictly past the key", func(ctx SpecContext) {
				var res []entry
				Expect(gorp.NewRetrieve[int32, entry]().
					Entries(&res).
					After(1001).
					Limit(2).
					Exec(ctx, tx)).To(Succeed())
				Expect(res).To(Equal([]entry{
					{ID: 1002, Data: "data"},
					{ID: 1003, Data: "data"},
				}))
			})

			It("Should start past a key with no entry", func(ctx SpecContext) {
				var res []entry
				Expect(gorp.NewRetrieve[int32, entry]().
					Entries(&res).
					After(999).
					Limit(1).
					Exec(ctx, tx)).To(Succeed())
				Expect(res).To(Equal([]entry{{ID: 1000, Data: "data"}}))
			})

			It("Should return nothing past the last key", func(ctx SpecContext) {
				var res []entry
				Expect(gorp.NewRetrieve[int32, entry]().
					Entries(&res).
					After(1299).
					Exec(ctx, tx)).To(Succeed())
				Expect(res).To(BeEmpty())
			})

			It("Should page through a key filter", func(ctx SpecContext) {
				var res []entry
				Expect(gorp.NewRetrieve[int32, entry]().
					Entries(&res).
					Where(gorp.And(
						gorp.MatchKeys[int32, entry](1005, 1001, 1003, 1002),
						gorp.Match(func(_ gorp.Context, e *entry) (bool, error) {
							return e.ID != 1003, nil
						}),
					)).
					After(1001).
					Exec(ctx, tx)).To(Succeed())
				Expect(res).To(Equal([]entry{
					{ID: 1002, Data: "data"},
					{ID: 1005, Data: "data"},
				}))
			})

			It("Should drop the filter keys up to the key", func(ctx SpecContext) {
				var res []entry
				Expect(gorp.NewRetrieve[int32, entry]().
					Entries(&res).
					Where(gorp.MatchKeys[int32, entry](1005, 1000, 1001, 1003)).
					After(1001).
					Exec(ctx, tx)).To(Succeed())
				Expect(res).To(Equal([]entry{
					{ID: 1003, Data: "data"},
					{ID: 1005, Data: "data"},
				}))
			})

			It("Should check only the keys past the key", func(ctx SpecContext) {
				Expect(gorp.NewRetrieve[int32, entry]().
					Where(gorp.MatchKeys[int32, entry](1000, 1001)).
					After(1001).
					Exists(ctx, tx)).To(BeFalse())
				Expect(gorp.NewRetrieve[int32, entry]().
					Where(gorp.MatchKeys[int32, entry](1000, 1002)).
					After(1001).
					Exists(ctx, tx)).To(BeTrue())
				Expect(gorp.NewRetrieve[int32, entry]().
					Where(gorp.MatchKeys[int32, entry](1000, 1002)).
					After(1001).
					SkipMissingKeys().
					Exists(ctx, tx)).To(BeTrue())
			})

			It("Should count only the entries past the key", func(ctx SpecContext) {
				Expect(gorp.NewRetrieve[int32, entry]().
					After(1289).
					Count(ctx, tx)).To(Equal(10))
			})
		})
	})

	Describe("WhereRaw", func() {
		It(
			"Should filter entries by their raw bytes before decoding",
			func(ctx SpecContext) {
				var res []entry
				Expect(gorp.NewRetrieve[int32, entry]().
					Entries(&res).
					WhereRaw(func(_, data []byte) (bool, error) {
						return bytes.Contains(data, []byte("data")), nil
					}).
					Exec(ctx, tx),
				).To(Succeed())
				Expect(res).To(HaveLen(10))
			},
		)

		It(
			"Should skip entries that do not match the raw filter",
			func(ctx SpecContext) {
				var res []entry
				Expect(gorp.NewRetrieve[int32, entry]().
					Entries(&res).
					WhereRaw(func(_, _ []byte) (bool, error) {
						return false, nil
					}).
					Exec(ctx, tx),
				).To(Succeed())
				Expect(res).To(BeEmpty())
			},
		)

		It(
			"Should return an error if the filter encounters an error",
			func(ctx SpecContext) {
				var res []entry
				Expect(gorp.NewRetrieve[int32, entry]().
					Entries(&res).
					WhereRaw(func(_, _ []byte) (bool, error) {
						return true, errors.New("cat")
					}).
					Exec(ctx, tx),
				).To(MatchError(ContainSubstring("cat")))
				Expect(res).To(BeEmpty())
			},
		)

		It("Should expose the pebble key to the filter", func(ctx SpecContext) {
			var res []entry
			Expect(gorp.NewRetrieve[int32, entry]().
				Entries(&res).
				WhereRaw(func(key, _ []byte) (bool, error) {
					return len(key) > 0, nil
				}).
				Exec(ctx, tx),
			).To(Succeed())
			Expect(res).To(HaveLen(10))
		})

		It("Should filter a query bounded by keys", func(ctx SpecContext) {
			var res []entry
			Expect(gorp.NewRetrieve[int32, entry]().
				Entries(&res).
				Where(gorp.MatchKeys[int32, entry](1, 2, 3)).
				WhereRaw(func(key, _ []byte) (bool, error) {
					return bytes.HasSuffix(key, []byte{0, 0, 0, 2}), nil
				}).
				Exec(ctx, tx),
			).To(Succeed())
			Expect(res).To(Equal([]entry{entries[2]}))
		})
	})

	Describe("No Parameters", func() {
		It("Should return all entries for the given type", func(ctx SpecContext) {
			var res []entry
			Expect(gorp.NewRetrieve[int32, entry]().
				Entries(&res).
				Exec(ctx, tx),
			).To(Succeed())
			Expect(res).To(Equal(entries))
		})
		It("Should return the error of closing the iterator", func(ctx SpecContext) {
			closeErr := errors.New("close failed")
			failing := DeferClose(gorp.Wrap(
				closeFailingDB{DB: memkv.New(), err: closeErr},
				gorp.WithCodec(msgpack.Codec),
			))
			var res []entry
			Expect(gorp.NewRetrieve[int32, entry]().
				Entries(&res).
				Exec(ctx, failing),
			).To(MatchError(closeErr))
		})
	})
	Describe("GetFilterKeys", func() {
		It("Should return keys when Where(MatchKeys) has been called", func() {
			q := gorp.NewRetrieve[int32, entry]().Where(gorp.MatchKeys[int32, entry](1, 2, 3))
			keys := q.GetFilterKeys()
			Expect(keys).To(Equal([]int32{1, 2, 3}))
		})
		It("Should return false when no key filter is set", func() {
			q := gorp.NewRetrieve[int32, entry]()
			Expect(q.HasFilterKeys()).To(BeFalse())
		})
	})
	Describe("Failing filter", func() {
		var failing gorp.Filter[int32, entry]
		BeforeEach(func() {
			failing = gorp.Match[int32](func(_ gorp.Context, e *entry) (bool, error) {
				if e.ID == entries[1].ID {
					return false, query.ErrNotFound
				}
				return true, nil
			})
		})
		keys := func() gorp.Filter[int32, entry] {
			return gorp.MatchKeys[int32, entry](
				entries[0].GorpKey(),
				entries[1].GorpKey(),
			)
		}
		It("Should return the filter error from Exists", func(ctx SpecContext) {
			Expect(gorp.NewRetrieve[int32, entry]().
				Where(gorp.Match(func(_ gorp.Context, _ *entry) (bool, error) {
					return false, query.ErrNotFound
				})).
				Exists(ctx, tx)).Error().To(MatchError(query.ErrNotFound))
		})
		It("Should return the filter error from Exists on keys", func(ctx SpecContext) {
			Expect(gorp.NewRetrieve[int32, entry]().
				Where(keys()).
				Where(failing).
				Exists(ctx, tx)).Error().To(MatchError(query.ErrNotFound))
		})
		It("Should return the filter error from Count on keys", func(ctx SpecContext) {
			Expect(gorp.NewRetrieve[int32, entry]().
				Where(keys()).
				Where(failing).
				Count(ctx, tx)).Error().To(MatchError(query.ErrNotFound))
		})
	})
	Describe("Count", func() {
		Context("WhereKeys", func() {
			It("Should return the count of existing keys", func(ctx SpecContext) {
				Expect(gorp.NewRetrieve[int32, entry]().
					Where(gorp.MatchKeys[int32, entry](entries[0].GorpKey(), entries[1].GorpKey())).
					Count(ctx, tx)).To(Equal(2))
			})

			It("Should handle non-existent keys", func(ctx SpecContext) {
				Expect(gorp.NewRetrieve[int32, entry]().
					Where(gorp.MatchKeys[int32, entry](entries[0].GorpKey(), 444444)).
					Count(ctx, tx)).To(Equal(1))
			})
		})

		Context("Where", func() {
			It("Should count entries matching a filter", func(ctx SpecContext) {
				Expect(gorp.NewRetrieve[int32, entry]().
					Where(gorp.Match(func(_ gorp.Context, e *entry) (bool, error) { return e.ID < 5, nil })).
					Count(ctx, tx)).To(Equal(5))
			})

			It("Should return zero for non-matching filters", func(ctx SpecContext) {
				Expect(gorp.NewRetrieve[int32, entry]().
					Where(gorp.Match(func(_ gorp.Context, e *entry) (bool, error) { return e.ID > 100, nil })).
					Count(ctx, tx)).To(Equal(0))
			})

			It("Should AND multiple Where calls", func(ctx SpecContext) {
				Expect(gorp.NewRetrieve[int32, entry]().
					Where(gorp.Match(func(_ gorp.Context, e *entry) (bool, error) { return e.ID < 5, nil })).
					Where(gorp.Match(func(_ gorp.Context, e *entry) (bool, error) { return e.ID > 2, nil })).
					Count(ctx, tx)).To(Equal(2))
			})

			It(
				"Should pass the correct transaction in the Context of the Where clause",
				func(ctx SpecContext) {
					callCount := 0
					Expect(gorp.NewRetrieve[int32, entry]().
						Where(gorp.Match(func(gCtx gorp.Context, _ *entry) (bool, error) {
							callCount++
							Expect(gCtx.Context).To(BeIdenticalTo(ctx))
							Expect(gCtx.Snapshot).To(BeIdenticalTo(tx))
							return false, nil
						})).
						Count(ctx, tx)).To(Equal(0))
					Expect(callCount).To(BeNumerically(">", 0))
				},
			)
		})

		Context("WherePrefix", func() {
			var (
				r1 prefixEntry
				r2 prefixEntry
			)
			BeforeEach(func() {
				r1 = prefixEntry{ID: 123, Data: "data"}
				r2 = prefixEntry{ID: 456, Data: "data"}
			})
			BeforeEach(func(ctx SpecContext) {
				Expect(gorp.NewCreate[string, prefixEntry]().
					Entry(&r1).
					Exec(ctx, tx)).
					To(Succeed())
				Expect(gorp.NewCreate[string, prefixEntry]().
					Entry(&r2).
					Exec(ctx, tx)).
					To(Succeed())
			})

			It("Should count entries matching a prefix", func(ctx SpecContext) {
				Expect(gorp.NewRetrieve[string, prefixEntry]().
					WherePrefix([]byte("prefix-123")).
					Count(ctx, tx)).To(Equal(1))
			})

			It("Should return zero for non-matching prefix", func(ctx SpecContext) {
				Expect(gorp.NewRetrieve[string, prefixEntry]().
					WherePrefix([]byte("nonexistent-prefix")).
					Count(ctx, tx)).To(Equal(0))
			})

			It("Should work in combination with WhereKeys", func(ctx SpecContext) {
				Expect(gorp.NewRetrieve[string, prefixEntry]().
					Where(gorp.MatchKeys[string, prefixEntry](r1.GorpKey(), r2.GorpKey())).
					WherePrefix([]byte("prefix-123")).
					Count(ctx, tx)).To(Equal(1))
			})
		})

		Context("No Parameters", func() {
			It("Should count all entries", func(ctx SpecContext) {
				Expect(gorp.NewRetrieve[int32, entry]().Count(ctx, tx)).To(Equal(10))
			})
		})
	})
})

var _ = Describe("Retrieve", func() {
	Describe("Validate", func() {
		var (
			entries []entry
			tx      gorp.Tx
		)
		BeforeEach(func(ctx SpecContext) {
			tx = DeferClose(db.OpenTx())
			entries = make([]entry, 5)
			for i := range entries {
				entries[i] = entry{ID: int32(i), Data: "data"}
			}
			Expect(
				gorp.NewCreate[int32, entry]().Entries(&entries).Exec(ctx, tx),
			).To(Succeed())
		})

		It(
			"Should receive the final bound result set via execFilter",
			func(ctx SpecContext) {
				var seen []entry
				var res []entry
				Expect(gorp.NewRetrieve[int32, entry]().
					Entries(&res).
					Validate(func(_ gorp.Context, entries []entry) error {
						seen = append([]entry(nil), entries...)
						return nil
					}).
					Exec(ctx, tx)).To(Succeed())
				Expect(res).To(HaveLen(5))
				Expect(seen).To(Equal(res))
			},
		)

		It(
			"Should receive the filtered result set when Where is also set",
			func(ctx SpecContext) {
				var seen []entry
				var res []entry
				Expect(gorp.NewRetrieve[int32, entry]().
					Entries(&res).
					Where(gorp.Match(func(_ gorp.Context, e *entry) (bool, error) {
						return e.ID >= 2, nil
					})).
					Validate(func(_ gorp.Context, entries []entry) error {
						seen = entries
						return nil
					}).
					Exec(ctx, tx)).To(Succeed())
				Expect(res).To(HaveLen(3))
				Expect(seen).To(HaveLen(3))
			},
		)

		It("Should receive the result set via execKeys", func(ctx SpecContext) {
			var seen []entry
			var res []entry
			Expect(gorp.NewRetrieve[int32, entry]().
				Entries(&res).
				Where(gorp.MatchKeys[int32, entry](1, 3)).
				Validate(func(_ gorp.Context, entries []entry) error {
					seen = entries
					return nil
				}).
				Exec(ctx, tx)).To(Succeed())
			Expect(res).To(HaveLen(2))
			Expect(seen).To(HaveLen(2))
		})

		It("Should short-circuit Exec with a validator error", func(ctx SpecContext) {
			var res []entry
			Expect(gorp.NewRetrieve[int32, entry]().
				Entries(&res).
				Validate(func(_ gorp.Context, _ []entry) error {
					return errors.New("validator rejected query")
				}).
				Exec(ctx, tx),
			).To(MatchError(ContainSubstring("validator rejected query")))
		})

		It(
			"Should short-circuit on the first validator error when multiple are attached",
			func(ctx SpecContext) {
				var (
					firstCalls, secondCalls, thirdCalls int
					res                                 []entry
				)
				Expect(gorp.NewRetrieve[int32, entry]().
					Entries(&res).
					Validate(func(_ gorp.Context, _ []entry) error {
						firstCalls++
						return nil
					}).
					Validate(func(_ gorp.Context, _ []entry) error {
						secondCalls++
						return errors.New("second validator failed")
					}).
					Validate(func(_ gorp.Context, _ []entry) error {
						thirdCalls++
						return nil
					}).
					Exec(ctx, tx),
				).To(MatchError(ContainSubstring("second validator failed")))
				Expect(firstCalls).To(Equal(1))
				Expect(secondCalls).To(Equal(1))
				Expect(thirdCalls).To(Equal(0))
			},
		)

		It("Should run all validators in order on success", func(ctx SpecContext) {
			var order []int
			var res []entry
			Expect(gorp.NewRetrieve[int32, entry]().
				Entries(&res).
				Validate(func(_ gorp.Context, _ []entry) error { order = append(order, 1); return nil }).
				Validate(func(_ gorp.Context, _ []entry) error { order = append(order, 2); return nil }).
				Validate(func(_ gorp.Context, _ []entry) error { order = append(order, 3); return nil }).
				Exec(ctx, tx)).To(Succeed())
			Expect(order).To(Equal([]int{1, 2, 3}))
		})

		It(
			"Should observe an empty slice when no entries match",
			func(ctx SpecContext) {
				var seen []entry
				var res []entry
				Expect(gorp.NewRetrieve[int32, entry]().
					Entries(&res).
					Where(gorp.Match(func(_ gorp.Context, e *entry) (bool, error) {
						return e.ID > 100, nil
					})).
					Validate(func(_ gorp.Context, entries []entry) error {
						seen = entries
						return nil
					}).
					Exec(ctx, tx)).To(Succeed())
				Expect(seen).To(BeEmpty())
				Expect(res).To(BeEmpty())
			},
		)

		It(
			"Should receive the filtered result set on Count with Where",
			func(ctx SpecContext) {
				var seen []entry
				Expect(gorp.NewRetrieve[int32, entry]().
					Where(gorp.Match(func(_ gorp.Context, e *entry) (bool, error) {
						return e.ID >= 2, nil
					})).
					Validate(func(_ gorp.Context, entries []entry) error {
						seen = append([]entry(nil), entries...)
						return nil
					}).
					Count(ctx, tx)).To(Equal(3))
				Expect(seen).To(HaveLen(3))
			},
		)

		It(
			"Should short-circuit Count with Where on a validator error",
			func(ctx SpecContext) {
				Expect(gorp.NewRetrieve[int32, entry]().
					Where(gorp.Match(func(_ gorp.Context, _ *entry) (bool, error) {
						return true, nil
					})).
					Validate(func(_ gorp.Context, _ []entry) error {
						return errors.New("count validator rejected query")
					}).
					Count(ctx, tx)).
					Error().
					To(MatchError(ContainSubstring("count validator rejected query")))
			},
		)

		It(
			"Should preserve ErrNotFound when WhereKeys partial-match also triggers a validator error",
			func(ctx SpecContext) {
				var res []entry
				Expect(gorp.NewRetrieve[int32, entry]().
					Entries(&res).
					Where(gorp.MatchKeys[int32, entry](0, 1, 999)).
					Validate(func(_ gorp.Context, _ []entry) error {
						return errors.New("partial validator failure")
					}).
					Exec(ctx, tx)).To(SatisfyAll(
					MatchError(query.ErrNotFound),
					MatchError(ContainSubstring("partial validator failure")),
				))
			},
		)
	})
})
