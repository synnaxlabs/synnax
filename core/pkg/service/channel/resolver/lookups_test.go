// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package resolver_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("CompileConsistent", func() {
	createChannel := func(ctx context.Context, name string) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{Name: name, Virtual: true, DataType: telem.Float32T}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, ch.Key(), false)
			})).To(Succeed())
		})
		return ch
	}

	It("Should compile and check once when no lookup changes", func(ctx SpecContext) {
		var compiles, checks int
		Expect(resolver.CompileConsistent(ctx, db, func(
			_ gorp.Snapshot,
			lookups *resolver.Lookups,
		) (int, error) {
			compiles++
			lookups.Record(func(context.Context, gorp.Snapshot) (bool, error) {
				checks++
				return true, nil
			})
			return 42, nil
		})).To(Equal(42))
		Expect(compiles).To(Equal(1))
		Expect(checks).To(Equal(1))
	})

	Describe("CheckedRead", func() {
		name := func(ctx context.Context, snap gorp.Snapshot, k channel.Key) (string, error) {
			var ch channel.Channel
			err := svc.NewRetrieve().
				Where(channel.MatchKeys(k)).
				Entry(&ch).
				Exec(ctx, snap)
			return ch.Name, err
		}
		same := func(a, b string) bool { return a == b }

		It("Should compile again when a read changes inside the first compile", func(
			ctx SpecContext,
		) {
			ch := createChannel(ctx, "checked_read_before")
			var compiles int
			got := MustSucceed(resolver.CompileConsistent(ctx, db, func(
				snap gorp.Snapshot,
				lookups *resolver.Lookups,
			) (string, error) {
				compiles++
				n, err := resolver.CheckedRead(snap, lookups, name, same)(ctx, ch.Key())
				if compiles == 1 {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return svc.NewWriter(tx).
							Rename(ctx, ch.Key(), "checked_read_after", false)
					})).To(Succeed())
				}
				return n, err
			}))
			Expect(compiles).To(Equal(2))
			Expect(got).To(Equal("checked_read_after"))
		})

		It("Should compile once when a read fails with the same error twice", func(
			ctx SpecContext,
		) {
			var compiles int
			Expect(resolver.CompileConsistent(ctx, db, func(
				snap gorp.Snapshot,
				lookups *resolver.Lookups,
			) (string, error) {
				compiles++
				Expect(resolver.CheckedRead(snap, lookups, name, same)(ctx, 1<<30)).
					Error().To(MatchError(query.ErrNotFound))
				return "", nil
			})).To(Equal(""))
			Expect(compiles).To(Equal(1))
		})
	})

	It("Should fail after five changed tries with no lock held", func(
		ctx SpecContext,
	) {
		var snaps []gorp.Snapshot
		Expect(resolver.CompileConsistent(ctx, db, func(
			snap gorp.Snapshot,
			lookups *resolver.Lookups,
		) (int, error) {
			snaps = append(snaps, snap)
			lookups.Record(func(context.Context, gorp.Snapshot) (bool, error) {
				return false, nil
			})
			return len(snaps), nil
		})).Error().To(MatchError(resolver.ErrLookupsChanged))
		Expect(snaps).To(HaveLen(5))
		Expect(snaps).To(HaveEach(BeIdenticalTo(db)))
	})

	It("Should stop waiting between tries when the context is cancelled", func(
		ctx SpecContext,
	) {
		cancelCtx, cancel := context.WithCancel(ctx)
		var compiles int
		Expect(resolver.CompileConsistent(cancelCtx, db, func(
			_ gorp.Snapshot,
			lookups *resolver.Lookups,
		) (int, error) {
			compiles++
			cancel()
			lookups.Record(func(context.Context, gorp.Snapshot) (bool, error) {
				return false, nil
			})
			return 42, nil
		})).Error().To(MatchError(context.Canceled))
		Expect(compiles).To(Equal(1))
	})

	It("Should return the error of a check", func(ctx SpecContext) {
		Expect(resolver.CompileConsistent(ctx, db, func(
			_ gorp.Snapshot,
			lookups *resolver.Lookups,
		) (int, error) {
			lookups.Record(func(context.Context, gorp.Snapshot) (bool, error) {
				return false, errors.New("check failed")
			})
			return 42, nil
		})).Error().To(MatchError("check failed"))
	})

	Describe("A channel that changes before the check", func() {
		// recompiled compiles to the symbol that resolve returns. It calls change
		// inside
		// the first compile, after the resolve, and expects a second one.
		recompiled := func(
			ctx context.Context,
			resolve func(arc.SymbolResolver) (*symbol.Symbol, error),
			change func(),
		) (*symbol.Symbol, error) {
			GinkgoHelper()
			var compiles int
			sym, err := resolver.CompileConsistent(ctx, db, func(
				snap gorp.Snapshot,
				lookups *resolver.Lookups,
			) (*symbol.Symbol, error) {
				compiles++
				sym, err := resolve(resolver.NewChecked(svc, snap, lookups))
				if compiles == 1 {
					change()
				}
				return sym, err
			})
			Expect(compiles).To(Equal(2))
			return sym, err
		}
		rename := func(ctx context.Context, k channel.Key, name string) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Rename(ctx, k, name, false)
			})).To(Succeed())
		}

		It("Should compile again when a resolved channel is renamed", func(
			ctx SpecContext,
		) {
			ch := createChannel(ctx, UniqueChannelName())
			Expect(recompiled(ctx, func(r arc.SymbolResolver) (*symbol.Symbol, error) {
				return r.Resolve(ctx, ch.Name)
			}, func() { rename(ctx, ch.Key(), UniqueChannelName()) })).
				Error().To(MatchError(query.ErrNotFound))
		})

		It("Should compile again when a channel by key is renamed", func(
			ctx SpecContext,
		) {
			ch, name := createChannel(ctx, UniqueChannelName()), UniqueChannelName()
			Expect(recompiled(ctx, func(r arc.SymbolResolver) (*symbol.Symbol, error) {
				return r.ResolveKey(ctx, uint32(ch.Key()))
			}, func() { rename(ctx, ch.Key(), name) })).To(HaveField("Name", name))
		})

		It("Should compile again when a missing channel is created", func(
			ctx SpecContext,
		) {
			var (
				ch   channel.Channel
				name = UniqueChannelName()
			)
			sym := MustSucceed(recompiled(
				ctx,
				func(r arc.SymbolResolver) (*symbol.Symbol, error) {
					return r.Resolve(ctx, name)
				},
				func() { ch = createChannel(ctx, name) },
			))
			Expect(sym.ID).To(Equal(int(ch.Key())))
		})
	})
})

var _ = Describe("Lookups", func() {
	DescribeTable(
		"Unchanged",
		func(ctx SpecContext, answers []bool, unchanged bool) {
			lookups := &resolver.Lookups{}
			for _, same := range answers {
				lookups.Record(func(context.Context, gorp.Snapshot) (bool, error) {
					return same, nil
				})
			}
			Expect(lookups.Unchanged(ctx, db)).To(Equal(unchanged))
		},
		Entry("Should hold with no lookups", nil, true),
		Entry(
			"Should hold when each lookup gives the same answer",
			[]bool{true, true},
			true,
		),
		Entry(
			"Should not hold when a lookup gives another answer",
			[]bool{true, false},
			false,
		),
	)

	It("Should return the error of a lookup", func(ctx SpecContext) {
		lookups := &resolver.Lookups{}
		lookups.Record(func(context.Context, gorp.Snapshot) (bool, error) {
			return false, errors.New("lookup failed")
		})
		Expect(lookups.Unchanged(ctx, db)).Error().To(MatchError("lookup failed"))
	})
})

var _ = Describe("RetryChanged", func() {
	// changing returns a function that returns resolver.ErrLookupsChanged for its first
	// changes calls, and counts each call in calls.
	changing := func(changes int, calls *int) func() (int, error) {
		return func() (int, error) {
			*calls++
			if *calls <= changes {
				return 0, resolver.ErrLookupsChanged
			}
			return 42, nil
		}
	}

	It("Should call again until the lookups hold", func(ctx SpecContext) {
		var calls int
		Expect(resolver.RetryChanged(ctx, changing(2, &calls))).To(Equal(42))
		Expect(calls).To(Equal(3))
	})

	It("Should fail after three changed calls", func(ctx SpecContext) {
		var calls int
		Expect(resolver.RetryChanged(ctx, changing(3, &calls))).Error().
			To(MatchError(resolver.ErrLookupsChanged))
		Expect(calls).To(Equal(3))
	})

	It("Should return another error at once", func(ctx SpecContext) {
		var calls int
		Expect(resolver.RetryChanged(ctx, func() (int, error) {
			calls++
			return 0, query.ErrNotFound
		})).Error().To(MatchError(query.ErrNotFound))
		Expect(calls).To(Equal(1))
	})

	It("Should stop waiting when the context is cancelled", func(ctx SpecContext) {
		cancelCtx, cancel := context.WithCancel(ctx)
		var calls int
		Expect(resolver.RetryChanged(cancelCtx, func() (int, error) {
			calls++
			cancel()
			return 0, resolver.ErrLookupsChanged
		})).Error().To(MatchError(context.Canceled))
		Expect(calls).To(Equal(1))
	})
})
