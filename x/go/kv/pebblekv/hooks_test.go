// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package pebblekv_test

import (
	"context"
	"iter"
	"slices"

	"github.com/cockroachdb/pebble/v2"
	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/kv/pebblekv"
	. "github.com/synnaxlabs/x/kv/pebblekv/testutil"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
)

var errRefused = errors.New("refused")

func openHooked(cfg pebblekv.Config) kv.DB {
	GinkgoHelper()
	cfg.Logger = NewNoopLogger()
	pdb := MustSucceed(pebble.Open("", &pebble.Options{
		FS:     vfs.NewMem(),
		Logger: cfg.Logger,
	}))
	return DeferClose(pebblekv.Wrap(pdb, cfg))
}

func refuseMarked(key []byte) error {
	if string(key) == "marked" {
		return errRefused
	}
	return nil
}

var _ = Describe("Hooks", func() {
	DescribeTable("Should fail a transaction operation that its hook refuses",
		func(ctx SpecContext, cfg pebblekv.Config, run func(kv.Tx, []byte) error) {
			db := openHooked(cfg)
			tx := db.OpenTx()
			Expect(run(tx, []byte("marked"))).To(MatchError(errRefused))
			Expect(run(tx, []byte("other"))).To(Succeed())
			Expect(tx.Close()).To(Succeed())
		},
		Entry("a get", pebblekv.Config{OnGet: refuseMarked},
			func(tx kv.Tx, key []byte) error {
				_, closer, err := tx.Get(key)
				if errors.Is(err, query.ErrNotFound) {
					return nil
				}
				if err != nil {
					return err
				}
				return closer.Close()
			},
		),
		Entry("an iterator", pebblekv.Config{OnIterate: refuseMarked},
			func(tx kv.Tx, key []byte) error {
				it, err := tx.OpenIterator(kv.IteratorOptions{LowerBound: key})
				if err != nil {
					return err
				}
				return it.Close()
			},
		),
		Entry("a set", pebblekv.Config{OnSet: refuseMarked},
			func(tx kv.Tx, key []byte) error {
				return tx.Set(context.Background(), key, []byte("value"))
			},
		),
		Entry("a delete", pebblekv.Config{OnDelete: refuseMarked},
			func(tx kv.Tx, key []byte) error {
				return tx.Delete(context.Background(), key)
			},
		),
	)

	Describe("OnCommit", func() {
		It(
			"Should give the hook the keys that the transaction set",
			func(ctx SpecContext) {
				var sets [][]byte
				db := openHooked(pebblekv.Config{OnCommit: func(
					_ context.Context,
					keys iter.Seq[[]byte],
					commit func() error,
				) error {
					for k := range keys {
						sets = append(sets, slices.Clone(k))
					}
					return commit()
				}})
				tx := db.OpenTx()
				Expect(tx.Set(ctx, []byte("a"), []byte("1"))).To(Succeed())
				Expect(tx.Delete(ctx, []byte("b"))).To(Succeed())
				Expect(tx.Set(ctx, []byte("c"), []byte("3"))).To(Succeed())
				Expect(tx.Commit(ctx)).To(Succeed())
				Expect(tx.Close()).To(Succeed())
				Expect(sets).To(Equal([][]byte{[]byte("a"), []byte("c")}))
				v, closer := MustSucceed2(db.Get([]byte("c")))
				Expect(v).To(Equal([]byte("3")))
				Expect(closer.Close()).To(Succeed())
			},
		)

		It(
			"Should not apply a transaction that the hook refuses",
			func(ctx SpecContext) {
				db := openHooked(pebblekv.Config{OnCommit: func(
					context.Context,
					iter.Seq[[]byte],
					func() error,
				) error {
					return errRefused
				}})
				tx := db.OpenTx()
				Expect(tx.Set(ctx, []byte("a"), []byte("1"))).To(Succeed())
				Expect(tx.Commit(ctx)).To(MatchError(errRefused))
				Expect(tx.Close()).To(Succeed())
				Expect(db.Get([]byte("a"))).Error().To(MatchError(query.ErrNotFound))
			},
		)

		It("Should not run for a write outside a transaction", func(ctx SpecContext) {
			db := openHooked(pebblekv.Config{
				OnSet: refuseMarked,
				OnCommit: func(
					context.Context,
					iter.Seq[[]byte],
					func() error,
				) error {
					return errRefused
				},
			})
			Expect(db.Set(ctx, []byte("marked"), []byte("1"))).To(Succeed())
			Expect(db.Delete(ctx, []byte("marked"))).To(Succeed())
		})
	})
})
