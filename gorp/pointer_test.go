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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	. "github.com/synnaxlabs/gorp/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/encoding/orc"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/validate"
)

type pointerEntry struct {
	ID   int32
	Name string
}

func (e pointerEntry) GorpKey() int32 { return e.ID }

// namedPointerEntry reads its receiver in CustomTypeName, so a call on a nil pointer
// panics.
type namedPointerEntry struct {
	ID     int32
	Suffix string
}

func (e namedPointerEntry) GorpKey() int32 { return e.ID }

func (e namedPointerEntry) CustomTypeName() string { return "named" + e.Suffix }

type genericPointerEntry[T any] struct {
	ID    int32
	Value T
}

func (e genericPointerEntry[T]) GorpKey() int32 { return e.ID }

// sharedEntry is a generic entry whose instances all store in one table.
type sharedEntry[T any] struct {
	ID    int32
	Value T
}

func (e sharedEntry[T]) GorpKey() int32 { return e.ID }

func (sharedEntry[T]) CustomTypeName() string { return "shared" }

type forms[T any] interface {
	*T
	gorp.Entry[int32]
}

// keepsStoredNames seeds the bytes that a release with value entries of T wrote: an
// entry and the record of an applied migration. It then checks that a table of *T reads
// and writes the entries under the name of T without running the migration again.
func keepsStoredNames[T gorp.Entry[int32], P forms[T]](
	ctx context.Context,
	newEntry func(int32) T,
) {
	GinkgoHelper()
	db := DeferClose(OpenGorpMsgpackDB())
	StartRun(db.Run)
	name := types.Name[T]()
	data := MustSucceed(msgpack.Codec.Encode(newEntry(1)))
	Expect(db.Set(ctx, append([]byte("gorp."+name), 0, 0, 0, 1), data)).To(Succeed())
	Expect(db.Set(
		ctx,
		[]byte("gorp.migration."+name),
		[]byte(`["count_runs"]`),
	)).To(Succeed())
	runs := 0
	migration := migrate.New(
		"count_runs",
		func(context.Context, gorp.Tx, alamos.Instrumentation) error {
			runs++
			return nil
		},
	)
	var tables []string
	DeferCleanup(db.Observe().OnChange(func(_ context.Context, c gorp.Commit) {
		for _, ch := range c.Changes {
			tables = append(tables, ch.Record.Table)
		}
	}))
	table := MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[int32, P]{
		DB:         db,
		Migrations: []gorp.Migration{migration},
	}))
	Expect(runs).To(BeZero())
	var e P
	Expect(table.NewRetrieve().
		Where(gorp.MatchKeys[int32, P](1)).
		Entry(&e).
		Exec(ctx, db)).To(Succeed())
	Expect(*e).To(Equal(newEntry(1)))
	Expect(table.NewCreate().Entry(P(new(newEntry(2)))).Exec(ctx, db)).
		To(Succeed())
	Expect(tables).To(Equal([]string{name}))
	stored, closer := MustSucceed2(db.Get(append([]byte("gorp."+name), 0, 0, 0, 2)))
	Expect(closer.Close()).To(Succeed())
	var second T
	Expect(msgpack.Codec.Decode(stored, &second)).To(Succeed())
	Expect(second).To(Equal(newEntry(2)))
}

var _ = Describe("Pointer entries", func() {
	Describe("Stored names", func() {
		It("Should read the stored entries of a plain type", func(ctx SpecContext) {
			keepsStoredNames[pointerEntry](ctx, func(k int32) pointerEntry {
				return pointerEntry{ID: k, Name: "a"}
			})
		})
		It(
			"Should read the stored entries of a custom named type",
			func(ctx SpecContext) {
				keepsStoredNames[namedPointerEntry](
					ctx,
					func(k int32) namedPointerEntry {
						return namedPointerEntry{ID: k}
					},
				)
			},
		)
		It("Should read the stored entries of a generic type", func(ctx SpecContext) {
			keepsStoredNames[genericPointerEntry[string]](
				ctx,
				func(k int32) genericPointerEntry[string] {
					return genericPointerEntry[string]{ID: k, Value: "a"}
				},
			)
		})
	})

	Describe("Queries", func() {
		var (
			db      *gorp.DB
			nameIdx *gorp.LookupIndex[int32, *pointerEntry, string]
			table   *gorp.Table[int32, *pointerEntry]
		)
		BeforeEach(func(ctx SpecContext) {
			db = DeferClose(OpenGorpMsgpackDB())
			StartRun(db.Run)
			nameIdx = gorp.NewLookupIndex(
				"name",
				func(e *pointerEntry) string { return e.Name },
			)
			table = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[int32, *pointerEntry]{
				DB:      db,
				Indexes: []gorp.Index[int32, *pointerEntry]{nameIdx},
			}))
			Expect(table.NewCreate().Entries(&[]*pointerEntry{
				{ID: 1, Name: "a"},
				{ID: 2, Name: "b"},
				{ID: 3, Name: "a"},
			}).Exec(ctx, db)).To(Succeed())
		})

		It(
			"Should retrieve entries by key into separate values",
			func(ctx SpecContext) {
				var entries []*pointerEntry
				Expect(table.NewRetrieve().
					Where(gorp.MatchKeys[int32, *pointerEntry](1, 2)).
					Entries(&entries).
					Exec(ctx, db)).To(Succeed())
				Expect(entries).To(HaveExactElements(
					&pointerEntry{ID: 1, Name: "a"},
					&pointerEntry{ID: 2, Name: "b"},
				))
			},
		)

		It(
			"Should retrieve entries by a scan into separate values",
			func(ctx SpecContext) {
				var entries []*pointerEntry
				Expect(
					table.NewRetrieve().Entries(&entries).Exec(ctx, db),
				).To(Succeed())
				Expect(entries).To(HaveExactElements(
					&pointerEntry{ID: 1, Name: "a"},
					&pointerEntry{ID: 2, Name: "b"},
					&pointerEntry{ID: 3, Name: "a"},
				))
			},
		)

		It("Should retrieve entries through an index", func(ctx SpecContext) {
			var entries []*pointerEntry
			Expect(table.NewRetrieve().
				Where(nameIdx.Filter("a")).
				Entries(&entries).
				Exec(ctx, db)).To(Succeed())
			Expect(entries).To(ConsistOf(
				&pointerEntry{ID: 1, Name: "a"},
				&pointerEntry{ID: 3, Name: "a"},
			))
		})

		It("Should iterate over entries", func(ctx SpecContext) {
			r := gorp.WrapReader[int32, *pointerEntry](db)
			entries, closer := MustSucceed2(r.OpenNexter(ctx))
			var collected []*pointerEntry
			for e := range entries {
				collected = append(collected, e)
			}
			Expect(closer.Close()).To(Succeed())
			Expect(collected).To(HaveExactElements(
				&pointerEntry{ID: 1, Name: "a"},
				&pointerEntry{ID: 2, Name: "b"},
				&pointerEntry{ID: 3, Name: "a"},
			))
		})

		It(
			"Should return a new value from each call to an iterator's Value",
			func(ctx SpecContext) {
				iter := MustSucceed(gorp.WrapReader[int32, *pointerEntry](db).
					OpenIterator(gorp.IterOptions{}))
				Expect(iter.First()).To(BeTrue())
				first := iter.Value()
				Expect(iter.Next()).To(BeTrue())
				second := iter.Value()
				Expect(iter.Close()).To(Succeed())
				Expect(first).ToNot(BeIdenticalTo(second))
				Expect(first).To(Equal(&pointerEntry{ID: 1, Name: "a"}))
				Expect(second).To(Equal(&pointerEntry{ID: 2, Name: "b"}))
			},
		)

		It("Should return a new value from each get", func(ctx SpecContext) {
			r := gorp.WrapReader[int32, *pointerEntry](db)
			first := MustSucceed(r.Get(ctx, 1))
			second := MustSucceed(r.Get(ctx, 2))
			Expect(first).ToNot(BeIdenticalTo(second))
			Expect(first).To(Equal(&pointerEntry{ID: 1, Name: "a"}))
			Expect(second).To(Equal(&pointerEntry{ID: 2, Name: "b"}))
		})

		It("Should update entries and their indexes", func(ctx SpecContext) {
			Expect(table.NewUpdate().
				Where(gorp.MatchKeys[int32, *pointerEntry](2)).
				Change(func(_ gorp.Context, e *pointerEntry) *pointerEntry {
					e.Name = "a"
					return e
				}).
				Exec(ctx, db)).To(Succeed())
			Expect(
				nameIdx.Get(ctx, db, "a"),
			).To(ConsistOf(int32(1), int32(2), int32(3)))
		})

		It("Should delete entries and their indexes", func(ctx SpecContext) {
			Expect(table.NewDelete().
				Where(gorp.MatchKeys[int32, *pointerEntry](1)).
				Exec(ctx, db)).To(Succeed())
			Expect(nameIdx.Get(ctx, db, "a")).To(ConsistOf(int32(3)))
			Expect(table.NewRetrieve().
				Where(gorp.MatchKeys[int32, *pointerEntry](1)).
				Exec(ctx, db)).To(MatchError(query.ErrNotFound))
		})

		It(
			"Should report the value of a set and no value for a delete",
			func(ctx SpecContext) {
				var changes []gorp.EntryChange[int32, *pointerEntry]
				DeferCleanup(table.Observe().OnChange(func(
					_ context.Context,
					r gorp.TxReader[int32, *pointerEntry],
				) {
					for ch := range r {
						changes = append(changes, ch)
					}
				}))
				Expect(table.NewCreate().
					Entry(&pointerEntry{ID: 4, Name: "c"}).
					Exec(ctx, db)).To(Succeed())
				Expect(table.NewDelete().
					Where(gorp.MatchKeys[int32, *pointerEntry](4)).
					Exec(ctx, db)).To(Succeed())
				Expect(changes).To(HaveExactElements(
					gorp.EntryChange[int32, *pointerEntry]{
						Key:   4,
						Value: &pointerEntry{ID: 4, Name: "c"},
						Kind:  gorp.ChangeCreate,
					},
					gorp.EntryChange[int32, *pointerEntry]{
						Key:  4,
						Kind: gorp.ChangeDelete,
					},
				))
			},
		)

		It("Should refuse a nil entry and name its index", func(ctx SpecContext) {
			Expect(table.NewCreate().
				Entries(&[]*pointerEntry{{ID: 4}, nil}).
				Exec(ctx, db)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("entry 1 is nil")),
			))
			Expect(table.NewRetrieve().
				Where(gorp.MatchKeys[int32, *pointerEntry](4)).
				Exists(ctx, db)).To(BeFalse())
		})
	})

	DescribeTable(
		"Should read the links before an update and a delete of a pointer entry",
		func(ctx SpecContext, loaded bool) {
			kvs := DeferClose(memkv.New())
			pre := gorp.Wrap(kvs, gorp.WithCodec(msgpack.Codec))
			Expect(gorp.NewCreate[uint32, *refRack]().
				Entries(&[]*refRack{{Key: 1}, {Key: 2}}).
				Exec(ctx, pre)).To(Succeed())
			Expect(gorp.NewCreate[string, *refDevice]().
				Entry(&refDevice{Key: "d", Rack: 1}).
				Exec(ctx, pre)).To(Succeed())
			store := kvs
			if !loaded {
				store = &failOnceDB{DB: kvs, err: errors.New("populate failed")}
			}
			db := gorp.Wrap(store, gorp.WithCodec(msgpack.Codec))
			StartRun(db.Run)
			rack := gorp.NewKeyReference(
				gorp.KeyReferenceConfig[string, *refDevice, uint32]{
					Name:     "rack",
					Table:    "rack",
					OnDelete: gorp.Restrict,
					Kind:     gorp.Place,
					Targets:  func(d *refDevice) []uint32 { return []uint32{d.Rack} },
				},
			)
			devices := MustOpen(
				gorp.OpenTable(ctx, gorp.TableConfig[string, *refDevice]{
					DB:         db,
					Name:       "device",
					References: []gorp.Reference[string, *refDevice]{rack},
				}),
			)
			MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[uint32, *refRack]{
				DB:   db,
				Name: "rack",
			}))
			if loaded {
				Expect(rack.Get(ctx, nil, 1)).To(ConsistOf("d"))
			} else {
				Expect(
					rack.Get(ctx, nil, 1),
				).Error().
					To(MatchError(gorp.ErrIndexInvalid))
			}
			update := db.OpenTx()
			Expect(devices.NewUpdate().
				Where(gorp.MatchKeys[string, *refDevice]("d")).
				Change(func(_ gorp.Context, d *refDevice) *refDevice {
					d.Rack = 2
					return d
				}).
				Exec(ctx, update)).To(Succeed())
			Expect(gorp.ChangesOf(update)).To(HaveExactElements(SatisfyAll(
				HaveField("Added", []gorp.Link{rackLink(2)}),
				HaveField("Removed", []gorp.Link{rackLink(1)}),
			)))
			Expect(update.Close()).To(Succeed())
			del := DeferClose(db.OpenTx())
			Expect(devices.NewDelete().
				Where(gorp.MatchKeys[string, *refDevice]("d")).
				Exec(ctx, del)).To(Succeed())
			Expect(gorp.ChangesOf(del)).To(HaveExactElements(gorp.Change{
				Record:  gorp.NewTarget("device", "d"),
				Kind:    gorp.ChangeDelete,
				Removed: []gorp.Link{rackLink(1)},
				Links:   []gorp.Link{rackLink(1)},
			}))
		},
		Entry("when the index has loaded", true),
		Entry("when the index has not loaded", false),
	)

	Describe("Orc codec", func() {
		It("Should write and read pointer entries", func(ctx SpecContext) {
			db := DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(orc.Codec)))
			StartRun(db.Run)
			table := MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[int32, *orcEntry]{
				DB: db,
			}))
			Expect(table.NewCreate().
				Entry(&orcEntry{Key: 1, Name: "a"}).
				Exec(ctx, db)).To(Succeed())
			var e *orcEntry
			Expect(table.NewRetrieve().
				Where(gorp.MatchKeys[int32, *orcEntry](1)).
				Entry(&e).
				Exec(ctx, db)).To(Succeed())
			Expect(e).To(Equal(&orcEntry{Key: 1, Name: "a"}))
		})
	})

	Describe("Value entries", func() {
		It("Should panic when a table opens with a value entry", func(ctx SpecContext) {
			db := DeferClose(OpenGorpMsgpackDB())
			Expect(func() {
				MustSucceed(gorp.OpenTable(
					ctx,
					gorp.TableConfig[int32, pointerEntry]{DB: db},
				))
			}).To(PanicWith(
				"[gorp] - entry type gorp_test.pointerEntry is not a pointer",
			))
		})
		It("Should panic when a reader wraps a value entry", func() {
			db := DeferClose(OpenGorpMsgpackDB())
			Expect(func() {
				gorp.WrapReader[int32, pointerEntry](db)
			}).To(PanicWith(ContainSubstring("is not a pointer")))
		})
		It("Should panic when a writer wraps a value entry", func() {
			db := DeferClose(OpenGorpMsgpackDB())
			Expect(func() {
				gorp.WrapWriter[int32, pointerEntry](db)
			}).To(PanicWith(ContainSubstring("is not a pointer")))
		})
		It("Should panic when a query reads value entries", func(ctx SpecContext) {
			db := DeferClose(OpenGorpMsgpackDB())
			var entries []pointerEntry
			Expect(func() {
				Expect(gorp.NewRetrieve[int32, pointerEntry]().
					Entries(&entries).
					Exec(ctx, db)).To(Succeed())
			}).To(PanicWith(ContainSubstring("is not a pointer")))
		})
		It("Should panic when a query writes a value entry", func(ctx SpecContext) {
			db := DeferClose(OpenGorpMsgpackDB())
			Expect(func() {
				Expect(gorp.NewCreate[int32, pointerEntry]().
					Entry(pointerEntry{ID: 1}).
					Exec(ctx, db)).To(Succeed())
			}).To(PanicWith(ContainSubstring("is not a pointer")))
		})
	})

	Describe("Shared prefixes", func() {
		It(
			"Should write another type under the prefix of an open table",
			func(ctx SpecContext) {
				db := DeferClose(OpenGorpMsgpackDB())
				StartRun(db.Run)
				idx := gorp.NewLookupIndex(
					"id",
					func(e *sharedEntry[any]) int32 { return e.ID },
				)
				MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[int32, *sharedEntry[any]]{
					DB:      db,
					Indexes: []gorp.Index[int32, *sharedEntry[any]]{idx},
				}))
				Expect(gorp.NewCreate[int32, *sharedEntry[string]]().
					Entry(&sharedEntry[string]{ID: 1, Value: "a"}).
					Exec(ctx, db)).To(Succeed())
			},
		)
	})
})
