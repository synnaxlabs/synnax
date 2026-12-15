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
	"context"
	"math"
	"runtime"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	. "github.com/synnaxlabs/gorp/testutil"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/validate"
)

// optionalEntry has a field that MessagePack leaves out when it is empty, so a decode
// leaves that field as it was when the stored entry has none.
type optionalEntry struct {
	ID       int32  `json:"id"`
	Score    int64  `json:"score"`
	Optional string `json:"optional,omitempty"`
}

func (e optionalEntry) GorpKey() int32 { return e.ID }

// optionalEntries are stored with an optional field on each odd key.
func optionalEntries(n int) []optionalEntry {
	entries := make([]optionalEntry, n)
	for i := range entries {
		entries[i] = optionalEntry{ID: int32(i + 1), Score: int64(n - i)}
		if i%2 == 0 {
			entries[i].Optional = "set"
		}
	}
	return entries
}

func evenID[E interface{ GorpKey() int32 }](_ gorp.Context, e *E) (bool, error) {
	return (*e).GorpKey()%2 == 0, nil
}

func hasNoOptional(_ gorp.Context, e *optionalEntry) (bool, error) {
	return e.Optional == "", nil
}

func pointerHasNoOptional(_ gorp.Context, e **optionalEntry) (bool, error) {
	return (*e).Optional == "", nil
}

var _ = Describe("Decoding into the caller's values", func() {
	var (
		db       *gorp.DB
		pointers *gorp.Table[int32, *optionalEntry]
		score    *gorp.SortedIndex[int32, *optionalEntry, int64]
		stored   []optionalEntry
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(OpenGorpMsgpackDB())
		StartRun(db.Run)
		stored = optionalEntries(40)
		Expect(gorp.NewCreate[int32, optionalEntry]().
			Entries(&stored).
			Exec(ctx, db)).To(Succeed())
		score = gorp.NewSortedIndex(
			"score",
			func(e **optionalEntry) int64 { return (*e).Score },
		)
		pointers = MustOpen(gorp.OpenTable(
			ctx,
			gorp.TableConfig[int32, *optionalEntry]{
				DB:      db,
				Indexes: []gorp.Index[int32, *optionalEntry]{score},
			},
		))
	})
	keys := gorp.MatchKeys[int32, *optionalEntry]

	Describe("BindValues", func() {
		It("Should decode a read by keys into the values", func(ctx SpecContext) {
			out := []optionalEntry{{ID: 99}}
			Expect(gorp.BindValues(
				pointers.NewRetrieve().Where(keys(3, 1)),
				&out,
			).Exec(ctx, db)).To(Succeed())
			Expect(out).To(HaveExactElements(stored[2], stored[0]))
		})

		It("Should decode a filtered scan into the values", func(ctx SpecContext) {
			var out []optionalEntry
			Expect(gorp.BindValues(
				pointers.NewRetrieve().Where(gorp.Match(evenID[*optionalEntry])),
				&out,
			).Exec(ctx, db)).To(Succeed())
			Expect(out).To(HaveLen(20))
			for i, e := range out {
				Expect(e).To(Equal(stored[2*i+1]))
			}
		})

		It("Should decode an ordered read into the values", func(ctx SpecContext) {
			var out []optionalEntry
			Expect(gorp.BindValues(
				pointers.NewRetrieve().
					OrderBy(score.Ordered(gorp.DirectionAsc)).
					Limit(3),
				&out,
			).Exec(ctx, db)).To(Succeed())
			Expect(out).To(HaveExactElements(stored[39], stored[38], stored[37]))
		})

		It("Should return an error for a missing key", func(ctx SpecContext) {
			var out []optionalEntry
			Expect(gorp.BindValues(
				pointers.NewRetrieve().Where(keys(1, 99)),
				&out,
			).Exec(ctx, db)).To(MatchError(query.ErrNotFound))
		})

		It(
			"Should give the bound values to the entries binding",
			func(ctx SpecContext) {
				out := []optionalEntry{stored[0], stored[1]}
				r := gorp.BindValues(pointers.NewRetrieve(), &out)
				Expect(r.GetEntries().Bound()).To(BeTrue())
				Expect(r.GetEntries().IsMultiple()).To(BeTrue())
				Expect(
					r.GetEntries().All(),
				).To(HaveExactElements(&stored[0], &stored[1]))
				Expect(r.GetEntries().MapInPlace(
					func(e *optionalEntry) (*optionalEntry, bool, error) {
						return &optionalEntry{ID: e.ID * 10}, e.ID == 2, nil
					},
				)).To(Succeed())
				Expect(out).To(HaveExactElements(optionalEntry{ID: 20}))
			},
		)

		It("Should replace an earlier binding", func(ctx SpecContext) {
			var (
				out     []optionalEntry
				ignored []*optionalEntry
			)
			Expect(gorp.BindValues(
				pointers.NewRetrieve().Where(keys(2)).Entries(&ignored),
				&out,
			).Exec(ctx, db)).To(Succeed())
			Expect(out).To(HaveExactElements(stored[1]))
			Expect(ignored).To(BeEmpty())
		})
	})

	Describe("Index loads", func() {
		It(
			"Should not carry a field of one entry into the next",
			func(ctx SpecContext) {
				loaded := DeferClose(OpenGorpMsgpackDB())
				StartRun(loaded.Run)
				Expect(gorp.NewCreate[int32, optionalEntry]().
					Entries(&stored).
					Exec(ctx, loaded)).To(Succeed())
				optional := gorp.NewLookupIndex(
					"optional",
					func(e **optionalEntry) string { return (*e).Optional },
				)
				MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[int32, *optionalEntry]{
					DB:      loaded,
					Indexes: []gorp.Index[int32, *optionalEntry]{optional},
				}))
				var odd, even []int32
				for i := int32(1); i <= 40; i += 2 {
					odd = append(odd, i)
					even = append(even, i+1)
				}
				Expect(optional.Get(ctx, loaded, "set")).To(ConsistOf(odd))
				Expect(optional.Get(ctx, loaded, "")).To(ConsistOf(even))
			},
		)

		It(
			"Should not carry a field of one value entry into the next",
			func(ctx SpecContext) {
				loaded := DeferClose(OpenGorpMsgpackDB())
				StartRun(loaded.Run)
				Expect(gorp.NewCreate[int32, optionalEntry]().
					Entries(&stored).
					Exec(ctx, loaded)).To(Succeed())
				optional := gorp.NewLookupIndex(
					"optional",
					func(e *optionalEntry) string { return e.Optional },
				)
				MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[int32, optionalEntry]{
					DB:      loaded,
					Indexes: []gorp.Index[int32, optionalEntry]{optional},
				}))
				Expect(optional.Get(ctx, loaded, "")).To(HaveLen(20))
				Expect(optional.Get(ctx, loaded, "set")).To(HaveLen(20))
			},
		)

		It(
			"Should fail the index when an entry does not decode",
			func(ctx SpecContext) {
				loaded := DeferClose(OpenGorpMsgpackDB())
				StartRun(loaded.Run)
				Expect(loaded.Set(
					ctx,
					append([]byte("gorp."+types.Name[optionalEntry]()), 0, 0, 0, 1),
					[]byte{0xc1},
				)).To(Succeed())
				optional := gorp.NewLookupIndex(
					"optional",
					func(e **optionalEntry) string { return (*e).Optional },
				)
				MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[int32, *optionalEntry]{
					DB:      loaded,
					Indexes: []gorp.Index[int32, *optionalEntry]{optional},
				}))
				Expect(optional.Get(ctx, loaded, "")).Error().
					To(MatchError(gorp.ErrIndexInvalid))
			},
		)
	})

	Describe("Updates and deletes", func() {
		var all []int32
		BeforeEach(func() {
			all = make([]int32, 0, 41)
			for i := range 40 {
				all = append(all, int32(i+1))
			}
		})

		It(
			"Should update more entries than one block holds",
			func(ctx SpecContext) {
				Expect(pointers.NewUpdate().
					Where(keys(all...)).
					Change(func(_ gorp.Context, e *optionalEntry) *optionalEntry {
						e.Score = int64(e.ID) * 100
						return e
					}).
					Exec(ctx, db)).To(Succeed())
				Expect(pointers.NewUpdate().
					Where(gorp.Match(evenID[*optionalEntry])).
					Change(func(_ gorp.Context, e *optionalEntry) *optionalEntry {
						e.Score++
						return e
					}).
					Exec(ctx, db)).To(Succeed())
				var out []optionalEntry
				Expect(gorp.BindValues(pointers.NewRetrieve(), &out).
					Exec(ctx, db)).To(Succeed())
				Expect(out).To(HaveLen(40))
				for _, e := range out {
					want := int64(e.ID) * 100
					if e.ID%2 == 0 {
						want++
					}
					Expect(e.Score).To(Equal(want))
					Expect(e.Optional).To(Equal(stored[e.ID-1].Optional))
				}
			},
		)

		It(
			"Should not allocate an entry for each key that a delete does not find",
			func(ctx SpecContext) {
				missing := make([]int32, 0, 200_000)
				for k := range int32(200_000) {
					missing = append(missing, k+1000)
				}
				// Other goroutines also allocate, so keep the least of three runs.
				allocated := func(keys []int32) uint64 {
					GinkgoHelper()
					least := uint64(math.MaxUint64)
					for range 3 {
						tx := db.OpenTx()
						var before, after runtime.MemStats
						runtime.ReadMemStats(&before)
						Expect(pointers.NewDelete().
							Where(gorp.MatchKeys[int32, *optionalEntry](keys...)).
							Exec(ctx, tx)).To(Succeed())
						runtime.ReadMemStats(&after)
						Expect(tx.Close()).To(Succeed())
						least = min(least, after.TotalAlloc-before.TotalAlloc)
					}
					return least
				}
				foundFirst := allocated(append([]int32{1}, missing...))
				foundLast := allocated(append(missing, 1))
				// An entry for each key would be 6.4 MB.
				Expect(foundFirst).To(BeNumerically("~", foundLast, 3<<20))
			},
		)

		It(
			"Should delete more entries than one block holds",
			func(ctx SpecContext) {
				Expect(pointers.NewDelete().
					Where(keys(append(all, 99)...)).
					Exec(ctx, db)).To(Succeed())
				Expect(pointers.NewRetrieve().Count(ctx, db)).To(BeZero())
			},
		)
	})

	Describe("Pointer binds", func() {
		It(
			"Should decode each kept entry into its own value",
			func(ctx SpecContext) {
				var out []*optionalEntry
				Expect(pointers.NewRetrieve().
					Where(gorp.Match(evenID[*optionalEntry])).
					Entries(&out).
					Exec(ctx, db)).To(Succeed())
				Expect(out).To(HaveLen(20))
				for i, e := range out {
					Expect(*e).To(Equal(stored[2*i+1]))
				}
			},
		)

		It("Should decode a read by keys into its own values", func(ctx SpecContext) {
			ids := make([]int32, 0, 40)
			for i := range 40 {
				ids = append(ids, int32(40-i))
			}
			var out []*optionalEntry
			Expect(pointers.NewRetrieve().
				Where(keys(ids...)).
				Entries(&out).
				Exec(ctx, db)).To(Succeed())
			Expect(out).To(HaveLen(40))
			for i, e := range out {
				Expect(*e).To(Equal(stored[39-i]))
			}
		})

		It(
			"Should keep an earlier result when a later read rejects",
			func(ctx SpecContext) {
				var e *optionalEntry
				Expect(pointers.NewRetrieve().
					Where(keys(1, 2, 3)).
					Where(gorp.Match(func(_ gorp.Context, e **optionalEntry) (bool, error) {
						return (*e).ID != 3, nil
					})).
					Entry(&e).
					Exec(ctx, db)).To(Succeed())
				Expect(*e).To(Equal(stored[1]))
			},
		)
	})

	Describe("Entry", func() {
		It("Should leave the entry as it was on a one-key miss", func(ctx SpecContext) {
			e := optionalEntry{ID: 7, Optional: "before"}
			Expect(gorp.NewRetrieve[int32, optionalEntry]().
				Where(gorp.MatchKeys[int32, optionalEntry](99)).
				Entry(&e).
				Exec(ctx, db)).To(MatchError(query.ErrNotFound))
			Expect(e).To(Equal(optionalEntry{ID: 7, Optional: "before"}))
		})

		It("Should decode a one-key read into the entry", func(ctx SpecContext) {
			e := optionalEntry{Optional: "before"}
			Expect(gorp.NewRetrieve[int32, optionalEntry]().
				Where(gorp.MatchKeys[int32, optionalEntry](2)).
				Entry(&e).
				Exec(ctx, db)).To(Succeed())
			Expect(e).To(Equal(stored[1]))
		})

		It("Should keep the first entry of a read with a limit", func(ctx SpecContext) {
			var e optionalEntry
			Expect(gorp.NewRetrieve[int32, optionalEntry]().
				Where(gorp.MatchKeys[int32, optionalEntry](1, 2)).
				Limit(1).
				Entry(&e).
				Exec(ctx, db)).To(Succeed())
			Expect(e).To(Equal(stored[0]))
		})

		It("Should keep the first entry of an ordered read", func(ctx SpecContext) {
			var e *optionalEntry
			Expect(pointers.NewRetrieve().
				OrderBy(score.Ordered(gorp.DirectionDesc)).
				Entry(&e).
				Exec(ctx, db)).To(Succeed())
			Expect(*e).To(Equal(stored[0]))
		})
	})

	Describe("BindValue", func() {
		It("Should decode a one-key read into the value", func(ctx SpecContext) {
			out := optionalEntry{ID: 7, Optional: "before"}
			Expect(gorp.BindValue(
				pointers.NewRetrieve().Where(keys(2)),
				&out,
			).Exec(ctx, db)).To(Succeed())
			Expect(out).To(Equal(stored[1]))
		})

		It("Should leave the value as it was on a one-key miss", func(ctx SpecContext) {
			out := optionalEntry{ID: 7, Optional: "before"}
			Expect(gorp.BindValue(
				pointers.NewRetrieve().Where(keys(99)),
				&out,
			).Exec(ctx, db)).To(MatchError(query.ErrNotFound))
			Expect(out).To(Equal(optionalEntry{ID: 7, Optional: "before"}))
		})

		It(
			"Should leave the value as it was when a filter rejects every entry",
			func(ctx SpecContext) {
				out := optionalEntry{ID: 7, Optional: "before"}
				Expect(gorp.BindValue(
					pointers.NewRetrieve().
						Where(keys(1, 3)).
						Where(gorp.Match(evenID[*optionalEntry])),
					&out,
				).Exec(ctx, db)).To(MatchError(query.ErrNotFound))
				Expect(out).To(Equal(optionalEntry{ID: 7, Optional: "before"}))
				Expect(gorp.BindValue(
					pointers.NewRetrieve().Where(gorp.Match(
						func(gorp.Context, **optionalEntry) (bool, error) {
							return false, nil
						},
					)),
					&out,
				).Exec(ctx, db)).To(MatchError(query.ErrNotFound))
				Expect(out).To(Equal(optionalEntry{ID: 7, Optional: "before"}))
			},
		)

		It(
			"Should keep the last match of a filtered read by keys",
			func(ctx SpecContext) {
				out := optionalEntry{Optional: "before"}
				Expect(gorp.BindValue(
					pointers.NewRetrieve().
						Where(keys(2, 3, 4, 5)).
						Where(gorp.Match(pointerHasNoOptional)),
					&out,
				).Exec(ctx, db)).To(Succeed())
				Expect(out).To(Equal(stored[3]))
			},
		)

		It("Should keep the last match of a scan", func(ctx SpecContext) {
			var out optionalEntry
			Expect(gorp.BindValue(
				pointers.NewRetrieve().Where(gorp.Match(evenID[*optionalEntry])),
				&out,
			).Exec(ctx, db)).To(Succeed())
			Expect(out).To(Equal(stored[39]))
		})

		It("Should keep the first entry of a read with a limit", func(ctx SpecContext) {
			var out optionalEntry
			Expect(gorp.BindValue(
				pointers.NewRetrieve().Where(keys(1, 2)).Limit(1),
				&out,
			).Exec(ctx, db)).To(Succeed())
			Expect(out).To(Equal(stored[0]))
		})

		It("Should keep the first entry of an ordered read", func(ctx SpecContext) {
			var out optionalEntry
			Expect(gorp.BindValue(
				pointers.NewRetrieve().OrderBy(score.Ordered(gorp.DirectionDesc)),
				&out,
			).Exec(ctx, db)).To(Succeed())
			Expect(out).To(Equal(stored[0]))
		})

		It(
			"Should return an error for an ordered read with no match",
			func(ctx SpecContext) {
				out := optionalEntry{ID: 7}
				Expect(gorp.BindValue(
					pointers.NewRetrieve().
						Where(keys(1, 3)).
						Where(gorp.Match(evenID[*optionalEntry])).
						OrderBy(score.Ordered(gorp.DirectionDesc)),
					&out,
				).Exec(ctx, db)).To(MatchError(query.ErrNotFound))
				Expect(out).To(Equal(optionalEntry{ID: 7}))
			},
		)

		It(
			"Should keep the first entry of an ordered read with a limit",
			func(ctx SpecContext) {
				var out optionalEntry
				Expect(gorp.BindValue(
					pointers.NewRetrieve().
						OrderBy(score.Ordered(gorp.DirectionDesc)).
						Limit(2),
					&out,
				).Exec(ctx, db)).To(Succeed())
				Expect(out).To(Equal(stored[0]))
			},
		)

		It(
			"Should return an error for an ordered read with a limit and no match",
			func(ctx SpecContext) {
				out := optionalEntry{ID: 7}
				Expect(gorp.BindValue(
					pointers.NewRetrieve().
						Where(keys(1, 3)).
						Where(gorp.Match(evenID[*optionalEntry])).
						OrderBy(score.Ordered(gorp.DirectionDesc)).
						Limit(2),
					&out,
				).Exec(ctx, db)).To(MatchError(query.ErrNotFound))
				Expect(out).To(Equal(optionalEntry{ID: 7}))
			},
		)

		It("Should replace an earlier binding", func(ctx SpecContext) {
			var (
				out     optionalEntry
				ignored []optionalEntry
			)
			Expect(gorp.BindValue(
				gorp.BindValues(pointers.NewRetrieve().Where(keys(2)), &ignored),
				&out,
			).Exec(ctx, db)).To(Succeed())
			Expect(out).To(Equal(stored[1]))
			Expect(ignored).To(BeEmpty())
		})

		It("Should replace an earlier nil slice binding", func(ctx SpecContext) {
			var out optionalEntry
			Expect(gorp.BindValue(
				pointers.NewRetrieve().Where(keys(2)).Entries(nil),
				&out,
			).Exec(ctx, db)).To(Succeed())
			Expect(out).To(Equal(stored[1]))
		})

		It("Should be replaced by a later binding", func(ctx SpecContext) {
			var (
				ignored optionalEntry
				out     []optionalEntry
			)
			Expect(gorp.BindValues(
				gorp.BindValue(pointers.NewRetrieve().Where(keys(2)), &ignored),
				&out,
			).Exec(ctx, db)).To(Succeed())
			Expect(out).To(HaveExactElements(stored[1]))
			Expect(ignored).To(BeZero())
		})

		It("Should give the bound value to the entries binding", func() {
			out := stored[1]
			r := gorp.BindValue(pointers.NewRetrieve(), &out)
			Expect(r.GetEntries().Bound()).To(BeTrue())
			Expect(r.GetEntries().IsMultiple()).To(BeFalse())
			Expect(r.GetEntries().All()).To(HaveExactElements(&out))
			Expect(r.GetEntries().MapInPlace(
				func(e *optionalEntry) (*optionalEntry, bool, error) {
					return &optionalEntry{ID: e.ID * 10}, true, nil
				},
			)).To(Succeed())
			Expect(out).To(Equal(optionalEntry{ID: 20}))
			Expect(r.GetEntries().MapInPlace(
				func(e *optionalEntry) (*optionalEntry, bool, error) {
					return e, false, nil
				},
			)).To(Succeed())
			Expect(r.GetEntries().Bound()).To(BeFalse())
			Expect(r.GetEntries().All()).To(BeEmpty())
		})
	})

	Describe("Count and exists with a filter", func() {
		It("Should count by keys", func(ctx SpecContext) {
			Expect(gorp.NewRetrieve[int32, optionalEntry]().
				Where(gorp.MatchKeys[int32, optionalEntry](1, 2, 3, 4)).
				Where(gorp.Match(evenID[optionalEntry])).
				Count(ctx, db)).To(Equal(2))
		})

		It("Should report whether a key exists", func(ctx SpecContext) {
			Expect(gorp.NewRetrieve[int32, optionalEntry]().
				Where(gorp.MatchKeys[int32, optionalEntry](1, 3)).
				Where(gorp.Match(evenID[optionalEntry])).
				Exists(ctx, db)).To(BeFalse())
			Expect(gorp.NewRetrieve[int32, optionalEntry]().
				Where(gorp.MatchKeys[int32, optionalEntry](1, 4)).
				Where(gorp.Match(evenID[optionalEntry])).
				Exists(ctx, db)).To(BeTrue())
		})

		It("Should count by a scan", func(ctx SpecContext) {
			Expect(gorp.NewRetrieve[int32, optionalEntry]().
				Where(gorp.Match(evenID[optionalEntry])).
				Count(ctx, db)).To(Equal(20))
		})

		It("Should report whether a scan finds an entry", func(ctx SpecContext) {
			Expect(gorp.NewRetrieve[int32, optionalEntry]().
				Where(gorp.Match(func(_ gorp.Context, e *optionalEntry) (bool, error) {
					return e.ID > 40, nil
				})).
				Exists(ctx, db)).To(BeFalse())
			Expect(gorp.NewRetrieve[int32, optionalEntry]().
				Where(gorp.Match(func(_ gorp.Context, e *optionalEntry) (bool, error) {
					return e.ID == 40, nil
				})).
				Exists(ctx, db)).To(BeTrue())
		})
	})

	Describe("Rejected candidates", func() {
		matchKeys := gorp.MatchKeys[int32, optionalEntry](1, 2)
		noOptional := gorp.Match(hasNoOptional)
		DescribeTable(
			"Should zero a rejected candidate before the next decode",
			func(ctx SpecContext, read func(context.Context) ([]optionalEntry, error)) {
				Expect(read(ctx)).To(HaveExactElements(stored[1]))
			},
			Entry(
				"a scan into values",
				func(ctx context.Context) ([]optionalEntry, error) {
					var out []optionalEntry
					err := gorp.NewRetrieve[int32, optionalEntry]().
						Where(noOptional).
						Limit(1).
						Entries(&out).
						Exec(ctx, db)
					return out, err
				},
			),
			Entry(
				"a read by keys into values",
				func(ctx context.Context) ([]optionalEntry, error) {
					var out []optionalEntry
					err := gorp.NewRetrieve[int32, optionalEntry]().
						Where(matchKeys).
						Where(noOptional).
						Entries(&out).
						Exec(ctx, db)
					return out, err
				},
			),
			Entry(
				"a read by keys into an entry",
				func(ctx context.Context) ([]optionalEntry, error) {
					var e optionalEntry
					err := gorp.NewRetrieve[int32, optionalEntry]().
						Where(gorp.MatchKeys[int32, optionalEntry](1, 2, 3)).
						Where(noOptional).
						Entry(&e).
						Exec(ctx, db)
					return []optionalEntry{e}, err
				},
			),
			Entry(
				"a scan into pointers",
				func(ctx context.Context) ([]optionalEntry, error) {
					var out []*optionalEntry
					err := pointers.NewRetrieve().
						Where(gorp.Match(pointerHasNoOptional)).
						Limit(1).
						Entries(&out).
						Exec(ctx, db)
					if len(out) != 1 {
						return nil, err
					}
					return []optionalEntry{*out[0]}, err
				},
			),
			Entry(
				"a scan into bound values",
				func(ctx context.Context) ([]optionalEntry, error) {
					var out []optionalEntry
					err := gorp.BindValues(
						pointers.NewRetrieve().
							Where(gorp.Match(pointerHasNoOptional)).
							Limit(1),
						&out,
					).Exec(ctx, db)
					return out, err
				},
			),
			Entry(
				"an ordered read",
				func(ctx context.Context) ([]optionalEntry, error) {
					var out []optionalEntry
					err := gorp.BindValues(
						pointers.NewRetrieve().
							Where(gorp.MatchKeys[int32, *optionalEntry](1, 2)).
							Where(gorp.Match(pointerHasNoOptional)).
							OrderBy(score.Ordered(gorp.DirectionDesc)).
							Limit(1),
						&out,
					).Exec(ctx, db)
					return out, err
				},
			),
		)

		It(
			"Should zero a rejected candidate in a count by keys",
			func(ctx SpecContext) {
				Expect(gorp.NewRetrieve[int32, optionalEntry]().
					Where(gorp.MatchKeys[int32, optionalEntry](optionalIDs()...)).
					Where(noOptional).
					Count(ctx, db)).To(Equal(20))
			},
		)

		It("Should zero a rejected candidate in a count scan", func(ctx SpecContext) {
			Expect(gorp.NewRetrieve[int32, optionalEntry]().
				Where(noOptional).
				Count(ctx, db)).To(Equal(20))
		})

		It(
			"Should zero a rejected pointer candidate in a count",
			func(ctx SpecContext) {
				Expect(pointers.NewRetrieve().
					Where(gorp.Match(pointerHasNoOptional)).
					Count(ctx, db)).To(Equal(20))
			},
		)
	})

	Describe("Create", func() {
		It("Should create one bound entry", func(ctx SpecContext) {
			Expect(pointers.NewCreate().
				Entry(new(&optionalEntry{ID: 41})).
				Exec(ctx, db)).To(Succeed())
			var e optionalEntry
			Expect(gorp.NewRetrieve[int32, optionalEntry]().
				Where(gorp.MatchKeys[int32, optionalEntry](41)).
				Entry(&e).
				Exec(ctx, db)).To(Succeed())
			Expect(e).To(Equal(optionalEntry{ID: 41}))
		})

		It("Should refuse one nil bound entry", func(ctx SpecContext) {
			Expect(pointers.NewCreate().
				Entry(new(*optionalEntry)).
				Exec(ctx, db)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("entry 0 is nil")),
			))
		})
	})

	Describe("A nil slice binding", func() {
		nilBinding := SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("entries binding is nil")),
		)

		DescribeTable(
			"Should refuse the read",
			func(
				ctx SpecContext,
				query func() gorp.Retrieve[int32, *optionalEntry],
			) {
				Expect(query().Entries(nil).Exec(ctx, db)).To(nilBinding)
			},
			Entry("by keys", func() gorp.Retrieve[int32, *optionalEntry] {
				return pointers.NewRetrieve().Where(keys(1))
			}),
			Entry("by a scan", func() gorp.Retrieve[int32, *optionalEntry] {
				return pointers.NewRetrieve()
			}),
			Entry("by an order", func() gorp.Retrieve[int32, *optionalEntry] {
				return pointers.NewRetrieve().OrderBy(score.Ordered(gorp.DirectionAsc))
			}),
		)

		It("Should refuse the write and write nothing", func(ctx SpecContext) {
			Expect(pointers.NewCreate().Entries(nil).Exec(ctx, db)).To(nilBinding)
			Expect(pointers.NewRetrieve().Count(ctx, db)).To(Equal(40))
		})

		It("Should read after a later binding replaces it", func(ctx SpecContext) {
			var (
				one  *optionalEntry
				many []*optionalEntry
				vals []optionalEntry
			)
			r := pointers.NewRetrieve().Where(keys(1)).Entries(nil)
			Expect(r.Entries(&many).Exec(ctx, db)).To(Succeed())
			Expect(many).To(HaveExactElements(&stored[0]))
			Expect(r.Entry(&one).Exec(ctx, db)).To(Succeed())
			Expect(one).To(Equal(&stored[0]))
			Expect(gorp.BindValues(r, &vals).Exec(ctx, db)).To(Succeed())
			Expect(vals).To(HaveExactElements(stored[0]))
		})

		It("Should write after a later binding replaces it", func(ctx SpecContext) {
			Expect(pointers.NewCreate().
				Entries(nil).
				Entry(new(&optionalEntry{ID: 41})).
				Exec(ctx, db)).To(Succeed())
			Expect(pointers.NewRetrieve().Count(ctx, db)).To(Equal(41))
		})

		It("Should not affect a count or an exists check", func(ctx SpecContext) {
			r := pointers.NewRetrieve().Where(keys(1)).Entries(nil)
			Expect(r.Count(ctx, db)).To(Equal(1))
			Expect(r.Exists(ctx, db)).To(BeTrue())
		})

		It("Should leave the entries binding unbound", func() {
			r := pointers.NewRetrieve().Entries(nil)
			Expect(r.GetEntries().Bound()).To(BeFalse())
			Expect(r.GetEntries().IsMultiple()).To(BeFalse())
			Expect(r.GetEntries().All()).To(BeNil())
			called := false
			Expect(r.GetEntries().MapInPlace(
				func(e *optionalEntry) (*optionalEntry, bool, error) {
					called = true
					return e, true, nil
				},
			)).To(Succeed())
			Expect(called).To(BeFalse())
		})
	})
})

// optionalIDs returns the keys of the entries of optionalEntries(40).
func optionalIDs() []int32 {
	ids := make([]int32, 40)
	for i := range ids {
		ids[i] = int32(i + 1)
	}
	return ids
}
