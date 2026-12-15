// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package memkv_test

import (
	"context"
	"iter"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/kv/pebblekv"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var errRefused = errors.New("refused")

func set(ctx context.Context, db kv.DB, key string) error {
	GinkgoHelper()
	tx := db.OpenTx()
	defer func() { Expect(tx.Close()).To(Succeed()) }()
	if err := tx.Set(ctx, []byte(key), []byte("value")); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func stored(db kv.DB, key string) bool {
	GinkgoHelper()
	_, closer, err := db.Get([]byte(key))
	if errors.Is(err, query.ErrNotFound) {
		return false
	}
	Expect(err).ToNot(HaveOccurred())
	Expect(closer.Close()).To(Succeed())
	return true
}

var _ = Describe("KV", func() {
	Describe("New", func() {
		It("Should store a committed key", func(ctx SpecContext) {
			db := DeferClose(memkv.New())
			Expect(set(ctx, db, "a")).To(Succeed())
			Expect(stored(db, "a")).To(BeTrue())
		})
	})

	Describe("NewHooked", func() {
		It(
			"Should run the set hook of the config on a transaction",
			func(ctx SpecContext) {
				db := DeferClose(memkv.NewHooked(pebblekv.Config{
					OnSet: func([]byte) error { return errRefused },
				}))
				Expect(set(ctx, db, "a")).To(MatchError(errRefused))
				Expect(stored(db, "a")).To(BeFalse())
			},
		)

		It(
			"Should run the commit hook of the config on a transaction",
			func(ctx SpecContext) {
				var keys []string
				db := DeferClose(memkv.NewHooked(pebblekv.Config{
					OnCommit: func(
						_ context.Context,
						sets iter.Seq[[]byte],
						commit func() error,
					) error {
						for k := range sets {
							keys = append(keys, string(k))
						}
						return commit()
					},
				}))
				Expect(set(ctx, db, "a")).To(Succeed())
				Expect(keys).To(Equal([]string{"a"}))
				Expect(stored(db, "a")).To(BeTrue())
			},
		)

		It("Should open without a Logger in the config", func(ctx SpecContext) {
			db := DeferClose(memkv.NewHooked(pebblekv.Config{
				OnGet: func([]byte) error { return nil },
			}))
			Expect(set(ctx, db, "a")).To(Succeed())
			Expect(stored(db, "a")).To(BeTrue())
		})
	})
})
