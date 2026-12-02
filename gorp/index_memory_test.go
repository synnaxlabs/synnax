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
	"runtime"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

// heapAlloc returns the live heap after two collections.
func heapAlloc() int64 {
	runtime.GC()
	runtime.GC()
	var s runtime.MemStats
	runtime.ReadMemStats(&s)
	return int64(s.HeapAlloc)
}

var _ = Describe(
	"Index memory after a big transaction",
	func() {
		It(
			"Should not pin the keys of a big delete and recreate of entries that hold none",
			func(ctx SpecContext) {
				db := DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
				StartRun(db.Run)
				MustOpen(
					gorp.OpenTable(
						ctx,
						gorp.TableConfig[string, txLabel]{DB: db, Name: "txlabel"},
					),
				)
				labels := gorp.NewKeyReference(
					gorp.KeyReferenceConfig[int32, txItem, string]{
						Name:     "labels",
						Table:    "txlabel",
						OnDelete: gorp.Restrict,
						Kind:     gorp.Use,
						Targets:  func(e *txItem) []string { return e.Labels },
					},
				)
				items := MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[int32, txItem]{
					DB:         db,
					Name:       "txitem",
					References: []gorp.Reference[int32, txItem]{labels},
				}))
				const n = 200_000
				entries := make([]txItem, n)
				keys := make([]int32, n)
				for i := range n {
					keys[i] = int32(i)
					entries[i] = txItem{Key: int32(i), Name: "x"}
				}
				Expect(items.NewCreate().Entries(&entries).Exec(ctx, db)).To(Succeed())
				var none []txItem
				Expect(
					items.NewRetrieve().
						Where(labels.FilterHolding(false)).
						Entries(&none).
						Exec(ctx, db),
				).To(Succeed())
				Expect(none).To(HaveLen(n))
				before := heapAlloc()
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if err := items.NewDelete().
						Where(gorp.MatchKeys[int32, txItem](keys...)).
						Exec(ctx, tx); err != nil {
						return err
					}
					return items.NewCreate().Entries(&entries).Exec(ctx, tx)
				})).To(Succeed())
				for i := range 3 {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						if err := items.NewDelete().
							Where(gorp.MatchKeys[int32, txItem](int32(i))).
							Exec(ctx, tx); err != nil {
							return err
						}
						return items.NewCreate().Entry(&entries[i]).Exec(ctx, tx)
					})).To(Succeed())
				}
				after := heapAlloc()
				Expect(after - before).To(BeNumerically("<", 1<<20))
			},
		)
	},
)
