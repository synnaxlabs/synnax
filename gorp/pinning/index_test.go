// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package pinning_test

import (
	"runtime"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

type txItem struct {
	Key    int32
	Name   string
	Labels []string
}

func (i txItem) GorpKey() int32 { return i.Key }

type txLabel struct{ Key string }

func (l txLabel) GorpKey() string { return l.Key }

// inUseFrom returns the live heap bytes whose allocation stack passes through a
// function whose name contains fn.
func inUseFrom(fn string) int64 {
	for range 3 {
		runtime.GC()
	}
	var records []runtime.MemProfileRecord
	n, _ := runtime.MemProfile(nil, false)
	for {
		records = make([]runtime.MemProfileRecord, n+64)
		var ok bool
		if n, ok = runtime.MemProfile(records, false); ok {
			records = records[:n]
			break
		}
	}
	var total int64
	for _, r := range records {
		frames := runtime.CallersFrames(r.Stack())
		for {
			f, more := frames.Next()
			if strings.Contains(f.Function, fn) {
				total += r.InUseBytes()
				break
			}
			if !more {
				break
			}
		}
	}
	return total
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
						gorp.TableConfig[string, *txLabel]{DB: db, Name: "txlabel"},
					),
				)
				labels := gorp.NewKeyReference(
					gorp.KeyReferenceConfig[int32, *txItem, string]{
						Name:     "labels",
						Table:    "txlabel",
						OnDelete: gorp.Restrict,
						Kind:     gorp.Use,
						Targets:  func(e **txItem) []string { return (*e).Labels },
					},
				)
				items := MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[int32, *txItem]{
					DB:         db,
					Name:       "txitem",
					References: []gorp.Reference[int32, *txItem]{labels},
				}))
				// Four times the room that an index keeps for staged changes between
				// transactions. Each structure that would pin these keys alone holds
				// more than the 16 KiB limit below.
				const n = 4096
				entries := make([]*txItem, n)
				keys := make([]int32, n)
				for i := range n {
					keys[i] = int32(i)
					entries[i] = &txItem{Key: int32(i), Name: "x"}
				}
				Expect(items.NewCreate().Entries(&entries).Exec(ctx, db)).To(Succeed())
				var none []*txItem
				Expect(
					items.NewRetrieve().
						Where(labels.FilterHolding(false)).
						Entries(&none).
						Exec(ctx, db),
				).To(Succeed())
				Expect(none).To(HaveLen(n))
				before := inUseFrom("gorp/internal/index.")
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if err := items.NewDelete().
						Where(gorp.MatchKeys[int32, *txItem](keys...)).
						Exec(ctx, tx); err != nil {
						return err
					}
					return items.NewCreate().Entries(&entries).Exec(ctx, tx)
				})).To(Succeed())
				for i := range 3 {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						if err := items.NewDelete().
							Where(gorp.MatchKeys[int32, *txItem](int32(i))).
							Exec(ctx, tx); err != nil {
							return err
						}
						return items.NewCreate().Entry(&entries[i]).Exec(ctx, tx)
					})).To(Succeed())
				}
				after := inUseFrom("gorp/internal/index.")
				Expect(after - before).To(BeNumerically("<", 16<<10))
			},
		)
	},
)
