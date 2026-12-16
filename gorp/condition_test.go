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
	"sync"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

type conditionEntry struct {
	Key  string
	Data string
}

func (e conditionEntry) GorpKey() string { return e.Key }

var _ = Describe("Require", func() {
	var (
		db    *gorp.DB
		table *gorp.Table[string, *conditionEntry]
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
		table = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *conditionEntry]{
			DB: db,
		}))
	})
	create := func(ctx SpecContext, tx gorp.Tx, data string) error {
		return table.NewCreate().
			Entry(&conditionEntry{Key: "a", Data: data}).
			Exec(ctx, tx)
	}
	read := func(ctx SpecContext) string {
		var e *conditionEntry
		Expect(table.NewRetrieve().
			Where(gorp.MatchKeys[string, *conditionEntry]("a")).
			Entry(&e).
			Exec(ctx, db)).To(Succeed())
		return e.Data
	}

	It("Should commit when the key is still absent", func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			gorp.Require(tx, table.Absent("a"))
			return create(ctx, tx, "first")
		})).To(Succeed())
		Expect(read(ctx)).To(Equal("first"))
	})

	It("Should fail and write nothing when the key appeared", func(ctx SpecContext) {
		seen := MustSucceed(table.See(db, "a"))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return create(ctx, tx, "other")
		})).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			gorp.Require(tx, seen)
			return create(ctx, tx, "late")
		})).To(MatchError(gorp.ErrConflict))
		Expect(read(ctx)).To(Equal("other"))
	})

	It("Should fail when the entry changed since the read", func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return create(ctx, tx, "first")
		})).To(Succeed())
		seen := MustSucceed(table.See(db, "a"))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return create(ctx, tx, "second")
		})).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			gorp.Require(tx, seen)
			return create(ctx, tx, "late")
		})).To(MatchError(gorp.ErrConflict))
		Expect(read(ctx)).To(Equal("second"))
	})

	It("Should fail when the entry was deleted since the read", func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return create(ctx, tx, "first")
		})).To(Succeed())
		seen := MustSucceed(table.See(db, "a"))
		Expect(table.NewDelete().
			Where(gorp.MatchKeys[string, *conditionEntry]("a")).
			Exec(ctx, db)).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			gorp.Require(tx, seen)
			return create(ctx, tx, "late")
		})).To(MatchError(gorp.ErrConflict))
		Expect(table.NewRetrieve().
			Where(gorp.MatchKeys[string, *conditionEntry]("a")).
			Exec(ctx, db)).To(MatchError(query.ErrNotFound))
	})

	It("Should let one of many concurrent check-then-creates win without a condition",
		func(ctx SpecContext) {
			var (
				wins atomic.Int32
				wg   sync.WaitGroup
			)
			for range 64 {
				wg.Go(func() {
					defer GinkgoRecover()
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						exists := MustSucceed(table.NewRetrieve().
							Where(gorp.MatchKeys[string, *conditionEntry]("a")).
							Exists(ctx, tx))
						if exists {
							return nil
						}
						wins.Add(1)
						return create(ctx, tx, "won")
					})).To(Succeed())
				})
			}
			wg.Wait()
			Expect(wins.Load()).To(BeEquivalentTo(1))
		})
})
