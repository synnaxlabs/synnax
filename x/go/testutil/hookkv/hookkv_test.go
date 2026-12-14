// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package hookkv_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/hookkv"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var errRefused = errors.New("refused")

func refuse(func() error) error { return errRefused }

func set(ctx context.Context, db kv.DB, key string) error {
	GinkgoHelper()
	tx := db.OpenTx()
	defer func() { Expect(tx.Close()).To(Succeed()) }()
	Expect(tx.Set(ctx, []byte(key), []byte("value"))).To(Succeed())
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

var _ = Describe("DB", func() {
	var db *hookkv.DB
	BeforeEach(func() { db = hookkv.Wrap(DeferClose(memkv.New())) })

	It("Should commit a transaction that no hook intercepts", func(ctx SpecContext) {
		Expect(set(ctx, db, "a")).To(Succeed())
		Expect(stored(db, "a")).To(BeTrue())
	})

	It("Should run a commit through the hook of its context", func(ctx SpecContext) {
		Expect(set(hookkv.WithHook(ctx, refuse), db, "a")).To(MatchError(errRefused))
		Expect(stored(db, "a")).To(BeFalse())
		Expect(set(ctx, db, "b")).To(Succeed())
	})

	It("Should run a commit that sets a marked key through the key hook",
		func(ctx SpecContext) {
			remove := db.HookKey([]byte("mark"), refuse)
			Expect(set(ctx, db, "x-mark-x")).To(MatchError(errRefused))
			Expect(stored(db, "x-mark-x")).To(BeFalse())
			Expect(set(ctx, db, "other")).To(Succeed())
			remove()
			Expect(set(ctx, db, "x-mark-x")).To(Succeed())
		},
	)

	It("Should run only the hook of the context when a key hook matches",
		func(ctx SpecContext) {
			var keyed bool
			db.HookKey([]byte("mark"), func(commit func() error) error {
				keyed = true
				return commit()
			})
			Expect(set(hookkv.WithHook(ctx, refuse), db, "mark")).
				To(MatchError(errRefused))
			Expect(keyed).To(BeFalse())
		},
	)

	DescribeTable(
		"Should fail an operation on a marked key until remove",
		func(ctx SpecContext, op hookkv.Op, run func(kv.Tx, []byte) error) {
			Expect(set(ctx, db, "x-mark-x")).To(Succeed())
			remove := db.FailOp(op, []byte("mark"), errRefused)
			tx := db.OpenTx()
			Expect(run(tx, []byte("x-mark-x"))).To(MatchError(errRefused))
			Expect(run(tx, []byte("other"))).To(Succeed())
			remove()
			Expect(run(tx, []byte("x-mark-x"))).To(Succeed())
			Expect(tx.Close()).To(Succeed())
		},
		Entry("a get", hookkv.OpGet, func(tx kv.Tx, key []byte) error {
			_, closer, err := tx.Get(key)
			if errors.Is(err, query.ErrNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			return closer.Close()
		}),
		Entry("an iterator", hookkv.OpIterate, func(tx kv.Tx, key []byte) error {
			it, err := tx.OpenIterator(kv.IteratorOptions{LowerBound: key})
			if err != nil {
				return err
			}
			return it.Close()
		}),
		Entry("a set", hookkv.OpSet, func(tx kv.Tx, key []byte) error {
			return tx.Set(context.Background(), key, []byte("value"))
		}),
		Entry("a delete", hookkv.OpDelete, func(tx kv.Tx, key []byte) error {
			return tx.Delete(context.Background(), key)
		}),
	)

	Describe("Hold", func() {
		It("Should hold the first commit until release, and pass later commits",
			func(ctx SpecContext) {
				held, release := make(chan struct{}), make(chan struct{})
				db.HookKey([]byte("mark"), hookkv.Hold(held, release))
				first := make(chan error, 1)
				go func() {
					defer GinkgoRecover()
					first <- set(ctx, db, "mark-1")
				}()
				Eventually(held).Should(BeClosed())
				Consistently(first).ShouldNot(Receive())
				Expect(stored(db, "mark-1")).To(BeFalse())
				Expect(set(ctx, db, "mark-2")).To(Succeed())
				close(release)
				Eventually(first).Should(Receive(BeNil()))
				Expect(stored(db, "mark-1")).To(BeTrue())
			},
		)
	})
})
