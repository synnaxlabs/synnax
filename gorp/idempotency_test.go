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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	. "github.com/synnaxlabs/gorp/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

type uuidEntry struct{ ID uuid.UUID }

func (e uuidEntry) GorpKey() uuid.UUID { return e.ID }

// prefixedEntry is an entry whose table name sits under the idempotency prefix.
type prefixedEntry struct{ ID int32 }

func (prefixedEntry) CustomTypeName() string { return "idempotency.entry" }

func (e prefixedEntry) GorpKey() int32 { return e.ID }

// coveringEntry is an entry whose table prefix covers the idempotency prefix.
type coveringEntry struct{ ID int32 }

func (coveringEntry) CustomTypeName() string { return "idem" }

func (e coveringEntry) GorpKey() int32 { return e.ID }

// faultyTx fails each iterator it opens and each write over the idempotency records.
type faultyTx struct {
	gorp.Tx
	iterErr, setErr error
}

func isIdempotency(k []byte) bool {
	return bytes.HasPrefix(k, []byte("gorp.idempotency."))
}

func (t faultyTx) OpenIterator(opts kv.IteratorOptions) (kv.Iterator, error) {
	if t.iterErr != nil && isIdempotency(opts.LowerBound) {
		return nil, t.iterErr
	}
	return t.Tx.OpenIterator(opts)
}

func (t faultyTx) Set(ctx context.Context, k, v []byte) error {
	if t.setErr != nil && isIdempotency(k) {
		return t.setErr
	}
	return t.Tx.Set(ctx, k, v)
}

// childEntry is an entry that a delete of its parent entry deletes.
type childEntry struct{ ID, Parent int32 }

func (e childEntry) GorpKey() int32 { return e.ID }

var _ = Describe("Idempotency", func() {
	var (
		db      *gorp.DB
		entries *gorp.Table[int32, *entry]
		uuids   *gorp.Table[uuid.UUID, *uuidEntry]
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(OpenGorpMsgpackDB())
		StartRun(db.Run)
		entries = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[int32, *entry]{
			DB:              db,
			Name:            "entry",
			IdempotencyData: true,
		}))
		uuids = MustOpen(
			gorp.OpenTable(ctx, gorp.TableConfig[uuid.UUID, *uuidEntry]{DB: db}),
		)
	})

	recordKey := func(typeName, scope, k string) []byte {
		return []byte("gorp.idempotency." + typeName + "\x00" +
			string(rune(len(scope))) + scope + k)
	}

	record := func(at telem.TimeStamp, keys ...int32) gorp.IdempotencyRecord[int32] {
		return gorp.IdempotencyRecord[int32]{
			Keys:      keys,
			Hash:      []byte{1, 2, 3},
			CreatedAt: at,
		}
	}

	Describe("OpenTable", func() {
		It("Should refuse a table under the idempotency prefix", func(ctx SpecContext) {
			Expect(
				gorp.OpenTable(ctx, gorp.TableConfig[int32, *prefixedEntry]{DB: db}),
			).
				Error().
				To(MatchError(ContainSubstring("prefix of idempotency records")))
		})

		It("Should refuse a table whose prefix covers idempotency records", func(
			ctx SpecContext,
		) {
			Expect(
				gorp.OpenTable(ctx, gorp.TableConfig[int32, *coveringEntry]{DB: db}),
			).
				Error().
				To(MatchError(ContainSubstring("prefix of idempotency records")))
		})
	})

	Describe("Get", func() {
		It("Should return a not found error for a missing record", func() {
			Expect(entries.Idempotency().Get(db, "user", "a")).
				Error().To(MatchError(query.ErrNotFound))
		})

		It("Should reject an empty key", func(ctx SpecContext) {
			Expect(entries.Idempotency().Get(db, "user", "")).
				Error().To(MatchError(ContainSubstring("idempotency key is empty")))
			Expect(
				entries.Idempotency().
					Set(ctx, DeferClose(db.OpenTx()), "user", "", record(0)),
			).
				To(MatchError(ContainSubstring("idempotency key is empty")))
		})
	})

	Describe("Corrupt records", func() {
		It("Should return a zero record for a record that does not decode", func(
			ctx SpecContext,
		) {
			Expect(db.Set(ctx, recordKey("entry", "user", "a"), []byte{0xc1})).
				To(Succeed())
			Expect(entries.Idempotency().Get(db, "user", "a")).
				Error().To(MatchError(ContainSubstring("msgpack")))
		})

		It("Should return a zero record for a stored key that does not parse", func(
			ctx SpecContext,
		) {
			b := MustSucceed(msgpack.Codec.Encode(map[string]any{
				"keys":       []string{"not-a-uuid"},
				"hash":       []byte{1},
				"created_at": int64(1),
			}))
			Expect(db.Set(ctx, recordKey("uuidEntry", "user", "a"), b)).To(Succeed())
			Expect(uuids.Idempotency().Get(db, "user", "a")).
				Error().To(MatchError(ContainSubstring("invalid key")))
		})

		It("Should fail a sweep over a record that does not decode", func(
			ctx SpecContext,
		) {
			Expect(db.Set(ctx, recordKey("entry", "user", "a"), []byte{0xc1})).
				To(Succeed())
			tx := DeferClose(db.OpenTx())
			Expect(gorp.SweepIdempotency(ctx, tx, telem.Now())).Error().
				To(MatchError(ContainSubstring("msgpack")))
		})
	})

	Describe("Set", func() {
		It("Should return the keys of the record in order", func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return entries.Idempotency().
					Set(ctx, tx, "user", "a", record(5, 3, 1, 2))
			})).To(Succeed())
			Expect(entries.Idempotency().Get(db, "user", "a")).
				To(Equal(record(5, 3, 1, 2)))
		})

		It("Should store the keys of a UUID table", func(ctx SpecContext) {
			keys := []uuid.UUID{uuid.New(), uuid.New()}
			rec := gorp.IdempotencyRecord[uuid.UUID]{Keys: keys, Hash: []byte{9}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return uuids.Idempotency().Set(ctx, tx, "user", "a", rec)
			})).To(Succeed())
			Expect(uuids.Idempotency().Get(db, "user", "a")).To(Equal(rec))
		})

		It("Should be visible in the transaction that set it", func(ctx SpecContext) {
			tx := DeferClose(db.OpenTx())
			Expect(entries.Idempotency().Set(ctx, tx, "user", "a", record(1, 1))).
				To(Succeed())
			Expect(entries.Idempotency().Get(tx, "user", "a")).To(Equal(record(1, 1)))
		})

		It(
			"Should leave no record when the transaction does not commit",
			func(ctx SpecContext) {
				tx := db.OpenTx()
				Expect(entries.Idempotency().Set(ctx, tx, "user", "a", record(1, 1))).
					To(Succeed())
				Expect(tx.Close()).To(Succeed())
				Expect(entries.Idempotency().Get(db, "user", "a")).
					Error().To(MatchError(query.ErrNotFound))
			},
		)

		It(
			"Should keep the records of each scope, key, and table apart",
			func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					idx := entries.Idempotency()
					if err := idx.Set(ctx, tx, "a", "bc", record(1, 1)); err != nil {
						return err
					}
					if err := idx.Set(ctx, tx, "ab", "c", record(2, 2)); err != nil {
						return err
					}
					return idx.Set(ctx, tx, "b", "bc", record(3, 3))
				})).To(Succeed())
				idx := entries.Idempotency()
				Expect(idx.Get(db, "a", "bc")).To(Equal(record(1, 1)))
				Expect(idx.Get(db, "ab", "c")).To(Equal(record(2, 2)))
				Expect(idx.Get(db, "b", "bc")).To(Equal(record(3, 3)))
				Expect(uuids.Idempotency().Get(db, "a", "bc")).
					Error().To(MatchError(query.ErrNotFound))
			},
		)

		It(
			"Should keep records out of the entries of the table",
			func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if err := entries.NewCreate().
						Entry(new(&entry{ID: 1, Data: "a"})).Exec(ctx, tx); err != nil {
						return err
					}
					return entries.Idempotency().Set(ctx, tx, "user", "a", record(1, 1))
				})).To(Succeed())
				var res []*entry
				Expect(entries.NewRetrieve().Entries(&res).Exec(ctx, db)).To(Succeed())
				Expect(res).To(Equal([]*entry{{ID: 1, Data: "a"}}))
			},
		)

		It("Should add no change to the transaction", func(ctx SpecContext) {
			tx := DeferClose(db.OpenTx())
			Expect(entries.Idempotency().Set(ctx, tx, "user", "a", record(1, 1))).
				To(Succeed())
			Expect(gorp.ChangesOf(tx)).To(BeEmpty())
		})
	})

	Describe("Target", func() {
		DescribeTable(
			"Should return the Target that a write of the entry records",
			func(ctx SpecContext, named bool) {
				tx := DeferClose(db.OpenTx())
				var target gorp.Target
				if named {
					Expect(entries.NewCreate().Entry(new(&entry{ID: 7})).Exec(ctx, tx)).
						To(Succeed())
					target = entries.Idempotency().Target(7)
				} else {
					k := uuid.New()
					Expect(
						uuids.NewCreate().Entry(new(&uuidEntry{ID: k})).Exec(ctx, tx),
					).
						To(Succeed())
					target = uuids.Idempotency().Target(k)
				}
				Expect(gorp.ChangesOf(tx)).
					To(HaveExactElements(HaveField("Record", target)))
			},
			Entry("a table with a name", true),
			Entry("a table named by its type", false),
		)
	})

	Describe("Found", func() {
		It("Should store and return the keys that a create found", func(
			ctx SpecContext,
		) {
			rec := record(1, 3, 1, 2)
			rec.Found = []int32{1}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return entries.Idempotency().Set(ctx, tx, "user", "a", rec)
			})).To(Succeed())
			Expect(entries.Idempotency().Get(db, "user", "a")).To(Equal(rec))
		})

		It("Should leave the found keys out of a record that found none", func(
			ctx SpecContext,
		) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return entries.Idempotency().Set(ctx, tx, "user", "a", record(1, 1))
			})).To(Succeed())
			b, closer := MustSucceed2(db.Get(recordKey("entry", "user", "a")))
			var stored map[string]any
			Expect(msgpack.Codec.Decode(b, &stored)).To(Succeed())
			Expect(closer.Close()).To(Succeed())
			Expect(stored).ToNot(HaveKey("found"))
		})

		It("Should return a stored found key that does not parse as an error", func(
			ctx SpecContext,
		) {
			b := MustSucceed(msgpack.Codec.Encode(map[string]any{
				"keys":       []string{uuid.New().String()},
				"found":      []string{"not-a-uuid"},
				"hash":       []byte{1},
				"created_at": int64(1),
			}))
			Expect(db.Set(ctx, recordKey("uuidEntry", "user", "a"), b)).To(Succeed())
			Expect(uuids.Idempotency().Get(db, "user", "a")).
				Error().To(MatchError(ContainSubstring("invalid key")))
		})
	})

	Describe("Data", func() {
		It("Should store and return the data of a record", func(ctx SpecContext) {
			rec := record(1, 1)
			rec.Data = []byte("sealed")
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return entries.Idempotency().Set(ctx, tx, "user", "a", rec)
			})).To(Succeed())
			Expect(entries.Idempotency().Get(db, "user", "a")).To(Equal(rec))
		})

		withData := func(keys ...int32) gorp.IdempotencyRecord[int32] {
			rec := record(1, keys...)
			rec.Data = []byte("sealed")
			return rec
		}

		It("Should clear the data of only the records that made a deleted entry", func(
			ctx SpecContext,
		) {
			Expect(entries.NewCreate().Entry(new(&entry{ID: 2})).Exec(ctx, db)).
				To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				idx := entries.Idempotency()
				if err := idx.Set(ctx, tx, "user", "a", withData(1, 2)); err != nil {
					return err
				}
				if err := idx.Set(ctx, tx, "other", "b", withData(2)); err != nil {
					return err
				}
				if err := idx.Set(ctx, tx, "user", "d", record(1, 2)); err != nil {
					return err
				}
				return idx.Set(ctx, tx, "user", "c", withData(3))
			})).To(Succeed())
			Expect(entries.NewDelete().
				Where(gorp.MatchKeys[int32, *entry](2)).
				Exec(ctx, db)).To(Succeed())
			Expect(entries.Idempotency().Get(db, "user", "d")).To(Equal(record(1, 2)))
			Expect(entries.Idempotency().Get(db, "user", "a")).
				To(Equal(record(1, 1, 2)))
			Expect(entries.Idempotency().Get(db, "other", "b")).To(Equal(record(1, 2)))
			Expect(entries.Idempotency().Get(db, "user", "c")).To(Equal(withData(3)))
		})

		It("Should clear the data of an entry that a cascade deletes", func(
			ctx SpecContext,
		) {
			children := MustOpen(
				gorp.OpenTable(ctx, gorp.TableConfig[int32, *childEntry]{
					DB:              db,
					IdempotencyData: true,
					References: []gorp.Reference[int32, *childEntry]{
						gorp.NewKeyReference(
							gorp.KeyReferenceConfig[int32, *childEntry, int32]{
								Name:     "parent",
								Table:    "entry",
								OnDelete: gorp.Cascade,
								Kind:     gorp.Place,
								Targets:  func(c **childEntry) []int32 { return []int32{(*c).Parent} },
							},
						),
					},
				}),
			)
			Expect(entries.NewCreate().Entry(new(&entry{ID: 1})).Exec(ctx, db)).
				To(Succeed())
			Expect(children.NewCreate().Entry(new(&childEntry{ID: 10, Parent: 1})).
				Exec(ctx, db)).To(Succeed())
			rec := gorp.IdempotencyRecord[int32]{
				Keys: []int32{10},
				Data: []byte("sealed"),
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return children.Idempotency().Set(ctx, tx, "user", "a", rec)
			})).To(Succeed())
			Expect(entries.NewDelete().
				Where(gorp.MatchKeys[int32, *entry](1)).
				Exec(ctx, db)).To(Succeed())
			Expect(children.Idempotency().Get(db, "user", "a")).
				To(Equal(gorp.IdempotencyRecord[int32]{Keys: []int32{10}}))
		})

		It("Should do nothing when a delete matches no entry", func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return entries.Idempotency().Set(ctx, tx, "user", "a", withData(1))
			})).To(Succeed())
			Expect(entries.NewDelete().
				Where(gorp.MatchKeys[int32, *entry](1)).
				Exec(ctx, db)).To(Succeed())
			Expect(entries.Idempotency().Get(db, "user", "a")).To(Equal(withData(1)))
		})

		Describe("ClearData", func() {
			It("Should clear the data of the records that name one of the keys", func(
				ctx SpecContext,
			) {
				recs := map[string]gorp.IdempotencyRecord[int32]{
					"a": withData(1, 2),
					"b": withData(2),
					"c": withData(3),
				}
				idx := entries.Idempotency()
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					for k, rec := range recs {
						if err := idx.Set(ctx, tx, "user", k, rec); err != nil {
							return err
						}
					}
					return nil
				})).To(Succeed())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return idx.ClearData(ctx, tx, []int32{2})
				})).To(Succeed())
				Expect(idx.Get(db, "user", "a")).To(Equal(record(1, 1, 2)))
				Expect(idx.Get(db, "user", "b")).To(Equal(record(1, 2)))
				Expect(idx.Get(db, "user", "c")).To(Equal(withData(3)))
			})

			It("Should do nothing for no keys", func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return entries.Idempotency().Set(ctx, tx, "user", "a", withData(1))
				})).To(Succeed())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return entries.Idempotency().ClearData(ctx, tx, nil)
				})).To(Succeed())
				Expect(entries.Idempotency().Get(db, "user", "a")).
					To(Equal(withData(1)))
			})
		})

		Describe("Failures", func() {
			errFault := errors.New("fault")
			deleteIn := func(ctx context.Context, tx gorp.Tx) error {
				return entries.NewDelete().
					Where(gorp.MatchKeys[int32, *entry](1)).
					Exec(ctx, tx)
			}
			BeforeEach(func(ctx SpecContext) {
				Expect(entries.NewCreate().Entry(new(&entry{ID: 1})).Exec(ctx, db)).
					To(Succeed())
			})

			It("Should fail a delete over a record that does not decode", func(
				ctx SpecContext,
			) {
				Expect(db.Set(
					ctx,
					[]byte("gorp.idempotency.entry\x00\x04usera"),
					[]byte{0xc1},
				)).To(Succeed())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return deleteIn(ctx, tx)
				})).To(MatchError(ContainSubstring("msgpack")))
			})

			It("Should fail a delete when the records cannot be read", func(
				ctx SpecContext,
			) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return deleteIn(ctx, faultyTx{Tx: tx, iterErr: errFault})
				})).To(MatchError(errFault))
			})

			It("Should fail a delete when a record cannot be written", func(
				ctx SpecContext,
			) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return entries.Idempotency().Set(ctx, tx, "user", "a", withData(1))
				})).To(Succeed())
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return deleteIn(ctx, faultyTx{Tx: tx, setErr: errFault})
				})).To(MatchError(errFault))
				Expect(entries.Idempotency().Get(db, "user", "a")).
					To(Equal(withData(1)))
			})
		})

		It("Should keep the data of a table that does not hold data", func(
			ctx SpecContext,
		) {
			k := uuid.New()
			Expect(uuids.NewCreate().Entry(new(&uuidEntry{ID: k})).Exec(ctx, db)).
				To(Succeed())
			rec := gorp.IdempotencyRecord[uuid.UUID]{
				Keys: []uuid.UUID{k},
				Data: []byte{1},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return uuids.Idempotency().Set(ctx, tx, "user", "a", rec)
			})).To(Succeed())
			Expect(uuids.NewDelete().
				Where(gorp.MatchKeys[uuid.UUID, *uuidEntry](k)).
				Exec(ctx, db)).To(Succeed())
			Expect(uuids.Idempotency().Get(db, "user", "a")).To(Equal(rec))
		})
	})

	Describe("SweepIdempotency", func() {
		It(
			"Should delete the records of every table created before a time",
			func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					idx := entries.Idempotency()
					if err := idx.Set(
						ctx,
						tx,
						"user",
						"old",
						record(10, 1),
					); err != nil {
						return err
					}
					if err := idx.Set(
						ctx,
						tx,
						"user",
						"new",
						record(20, 2),
					); err != nil {
						return err
					}
					return uuids.Idempotency().Set(
						ctx,
						tx,
						"user",
						"old",
						gorp.IdempotencyRecord[uuid.UUID]{CreatedAt: 5},
					)
				})).To(Succeed())
				var deleted int
				Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
					deleted, err = gorp.SweepIdempotency(ctx, tx, 20)
					return err
				})).To(Succeed())
				Expect(deleted).To(Equal(2))
				Expect(entries.Idempotency().Get(db, "user", "old")).
					Error().To(MatchError(query.ErrNotFound))
				Expect(uuids.Idempotency().Get(db, "user", "old")).
					Error().To(MatchError(query.ErrNotFound))
				Expect(entries.Idempotency().Get(db, "user", "new")).
					To(Equal(record(20, 2)))
			},
		)

		It("Should delete nothing when no record is older", func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return entries.Idempotency().Set(ctx, tx, "user", "a", record(10, 1))
			})).To(Succeed())
			tx := DeferClose(db.OpenTx())
			Expect(gorp.SweepIdempotency(ctx, tx, 10)).To(Equal(0))
		})
	})
})
