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
	"io"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

// countingKV counts the Gets of the transactions it opens.
type countingKV struct {
	kv.DB
	gets int
}

func (d *countingKV) OpenTx() kv.Tx { return countingTx{Tx: d.DB.OpenTx(), db: d} }

type countingTx struct {
	kv.Tx
	db *countingKV
}

func (t countingTx) Get(key []byte, opts ...any) ([]byte, io.Closer, error) {
	t.db.gets++
	return t.Tx.Get(key, opts...)
}

var _ = Describe("Delete", func() {
	var tx gorp.Tx
	BeforeEach(func() {
		tx = DeferClose(db.OpenTx())
	})

	Describe("WhereKeys", func() {
		It("Should delete an entry by key in the db", func(ctx SpecContext) {
			Expect(gorp.NewCreate[int32, *entry]().
				Entry(new(&entry{ID: 1, Data: "Synnax"})).
				Exec(ctx, tx)).To(Succeed())
			Expect(
				gorp.NewDelete[int32, *entry]().Where(gorp.MatchKeys[int32, *entry](1)).
					Exec(ctx, tx),
			).To(Succeed())
			Expect(
				gorp.NewRetrieve[int32, *entry]().Where(gorp.MatchKeys[int32, *entry](1)).
					Exists(ctx, tx),
			).To(BeFalse())
		})
		It(
			"Should NOT return an error if the entry does not exist",
			func(ctx SpecContext) {
				Expect(
					gorp.NewDelete[int32, *entry]().Where(gorp.MatchKeys[int32, *entry](1)).
						Exec(ctx, tx),
				).To(Succeed())
			},
		)
	})

	Describe("Where", func() {
		It("Should delete nothing when the filter fails", func(ctx SpecContext) {
			for i := range int32(10) {
				Expect(gorp.NewCreate[int32, *entry]().
					Entry(new(&entry{ID: i})).
					Exec(ctx, tx)).To(Succeed())
			}
			Expect(gorp.NewDelete[int32, *entry]().
				Where(gorp.Match(func(_ gorp.Context, e **entry) (bool, error) {
					if (*e).ID == 5 {
						return false, query.ErrNotFound
					}
					return true, nil
				})).
				Exec(ctx, tx)).To(MatchError(query.ErrNotFound))
			Expect(gorp.NewRetrieve[int32, *entry]().Count(ctx, tx)).To(Equal(10))
		})

		It("Should delete an entry by predicate in the db", func(ctx SpecContext) {
			Expect(gorp.NewCreate[int32, *entry]().
				Entry(new(&entry{ID: 1, Data: "Synnax"})).
				Exec(ctx, tx)).To(Succeed())
			Expect(
				gorp.NewDelete[int32, *entry]().Where(gorp.Match(func(_ gorp.Context, e **entry) (bool, error) {
					return (*e).Data == "Synnax", nil
				})).
					Exec(ctx, tx),
			).To(Succeed())
			Expect(
				gorp.NewRetrieve[int32, *entry]().Where(gorp.MatchKeys[int32, *entry](1)).
					Exists(ctx, tx),
			).To(BeFalse())
		})

		It(
			"Should not return an error if the entry does not exist",
			func(ctx SpecContext) {
				Expect(
					gorp.NewDelete[int32, *entry]().Where(gorp.Match(func(_ gorp.Context, e **entry) (bool, error) {
						return (*e).Data == "Synnax", nil
					})).
						Exec(ctx, tx),
				).To(Succeed())
			},
		)
	})

	Describe("Guard", func() {
		It(
			"Should prevent deletion if any of the guard functions fail",
			func(ctx SpecContext) {
				Expect(gorp.NewCreate[int32, *entry]().
					Entry(new(&entry{ID: 1, Data: "Synnax"})).
					Exec(ctx, tx)).To(Succeed())
				Expect(gorp.NewDelete[int32, *entry]().
					Where(gorp.MatchKeys[int32, *entry](1)).
					Guard(func(_ gorp.Context, e *entry) error {
						return validate.ErrValidation
					}).Exec(ctx, tx)).To(MatchError(validate.ErrValidation))
				Expect(
					gorp.NewRetrieve[int32, *entry]().Where(gorp.MatchKeys[int32, *entry](1)).
						Exists(ctx, tx),
				).To(BeTrue())
			},
		)

		It(
			"Should pass the correct transaction to the gorp context of the guard clause",
			func(ctx SpecContext) {
				Expect(gorp.NewCreate[int32, *entry]().
					Entry(new(&entry{ID: 22, Data: "Synnax"})).
					Exec(ctx, tx)).To(Succeed())
				Expect(gorp.NewDelete[int32, *entry]().
					Where(gorp.MatchKeys[int32, *entry](22)).
					Guard(func(gCtx gorp.Context, _ *entry) error {
						Expect(gCtx.Snapshot).To(BeIdenticalTo(tx))
						Expect(gCtx.Context).To(BeIdenticalTo(ctx))
						return validate.ErrValidation
					}).Exec(ctx, tx)).To(MatchError(validate.ErrValidation))
				Expect(
					gorp.NewRetrieve[int32, *entry]().Where(gorp.MatchKeys[int32, *entry](22)).
						Exists(ctx, tx),
				).To(BeTrue())
			},
		)
	})

	Describe("Reads", func() {
		var (
			store   *countingKV
			counted *gorp.DB
			records *gorp.Table[int32, *entry]
		)
		BeforeEach(func(ctx SpecContext) {
			store = &countingKV{DB: memkv.New()}
			counted = DeferClose(gorp.Wrap(store, gorp.WithCodec(msgpack.Codec)))
			records = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[int32, *entry]{
				DB:   counted,
				Name: "record",
			}))
			Expect(records.NewCreate().
				Entries(&[]*entry{{ID: 1}, {ID: 2}}).
				Exec(ctx, counted)).To(Succeed())
		})

		DescribeTable(
			"Should read each entry that it deletes once",
			func(ctx SpecContext, newDelete func() gorp.Delete[int32, *entry]) {
				tx := DeferClose(counted.OpenTx())
				store.gets = 0
				Expect(newDelete().
					Where(gorp.MatchKeys[int32, *entry](1, 2)).
					Exec(ctx, tx)).To(Succeed())
				Expect(store.gets).To(Equal(2))
				Expect(records.NewRetrieve().Count(ctx, tx)).To(BeZero())
			},
			Entry("through a Table", func() gorp.Delete[int32, *entry] {
				return records.NewDelete()
			}),
			Entry("with no Table", gorp.NewDelete[int32, *entry]),
		)
	})

	It(
		"Should refuse to delete more entries than the limit from a table that no "+
			"reference points at",
		func(ctx SpecContext) {
			limited := DeferClose(gorp.Wrap(
				memkv.New(),
				gorp.WithCodec(msgpack.Codec),
				gorp.WithMaxDeleteSize(2),
			))
			records := MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[int32, *entry]{
				DB:   limited,
				Name: "record",
			}))
			Expect(records.NewCreate().
				Entries(&[]*entry{{ID: 1}, {ID: 2}, {ID: 3}}).
				Exec(ctx, limited)).To(Succeed())
			Expect(records.NewDelete().
				Where(gorp.MatchKeys[int32, *entry](1, 2, 3)).
				Exec(ctx, limited)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"deleting 3 entries of record would change more than 2 entries",
				)),
			))
			Expect(records.NewRetrieve().Count(ctx, limited)).To(Equal(3))
			Expect(records.NewDelete().
				Where(gorp.MatchKeys[int32, *entry](1, 2)).
				Exec(ctx, limited)).To(Succeed())
			Expect(records.NewRetrieve().Count(ctx, limited)).To(Equal(1))
		},
	)
})
