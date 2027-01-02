// Copyright 2027 Synnax Labs, Inc.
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
	"strconv"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/analyzer/units"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("New", func() {
	It("Should resolve a channel by name", func(ctx SpecContext) {
		ch := &channel.Channel{
			Name:     "resolver_test_ch",
			Virtual:  true,
			DataType: telem.Float32T,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, ch)
		})).To(Succeed())

		sym := MustSucceed(
			resolver.New(svc, db, nil).Resolve(ctx, "resolver_test_ch"),
		)
		Expect(sym.Name).To(Equal("resolver_test_ch"))
		Expect(sym.Kind).To(Equal(symbol.KindChannel))
		Expect(sym.Type).To(Equal(types.Chan(types.F32())))
		Expect(sym.ID).To(Equal(int(ch.Key())))
		Expect(sym.Renameable).To(BeTrue())
	})

	Describe("Units", func() {
		const ignored = channel.UnitKey(telem.UnknownUnit)
		DescribeTable(
			"Should give the type of a channel the unit of its samples",
			func(
				ctx SpecContext,
				dt telem.DataType,
				unit channel.UnitKey,
				texts map[channel.UnitKey]string,
				named []channel.UnitKey,
				expected types.Type,
			) {
				ch := &channel.Channel{
					Name:     "resolver_units_ch",
					Virtual:  true,
					DataType: dt,
					Unit:     unit,
					Units:    texts,
				}
				uses := make([]channel.UnitUse, 0, len(named))
				tx := db.OpenTx()
				DeferClose(tx)
				Expect(svc.NewWriter(tx).Create(ctx, ch)).To(Succeed())
				for _, u := range named {
					uses = append(uses, channel.UnitUse{Channel: ch.Key(), Unit: u})
				}
				sym := MustSucceed(resolver.New(svc, tx, nil, uses...).
					Resolve(ctx, "resolver_units_ch"))
				Expect(sym.Type).To(Equal(types.Chan(expected)))
			},
			Entry("the unit of its new samples", telem.Float64T, channel.UnitKey(1),
				map[channel.UnitKey]string{0: "psi", 1: "bar"}, nil,
				units.In(types.F64(), "bar")),
			Entry("the unit that the program names", telem.Float64T, channel.UnitKey(1),
				map[channel.UnitKey]string{0: "psi", 1: "bar"}, []channel.UnitKey{0},
				units.In(types.F64(), "psi")),
			Entry(
				"none when the program ignores it",
				telem.Float64T,
				channel.UnitKey(0),
				map[channel.UnitKey]string{0: "psi"},
				[]channel.UnitKey{ignored},
				types.F64(),
			),
			Entry("none when it has none", telem.Float64T, channel.UnitKey(0),
				nil, nil, types.F64()),
			Entry("one that Arc cannot convert", telem.Float64T, channel.UnitKey(0),
				map[channel.UnitKey]string{0: "psig"}, nil,
				units.In(types.F64(), "psig")),
			Entry("nanoseconds that are no timestamps", telem.Int64T,
				channel.UnitKey(0), map[channel.UnitKey]string{0: "ns"}, nil,
				units.In(types.I64(), "ns")),
			Entry("one that Synnax does not know", telem.Float64T,
				channel.UnitKey(0), map[channel.UnitKey]string{0: "widgets"}, nil,
				types.WithUnit(types.F64(), &types.Unit{Name: "widgets"})),
			Entry("none when its samples measure nothing", telem.StringT,
				channel.UnitKey(0), map[channel.UnitKey]string{0: "psi"}, nil,
				types.String()),
		)
	})

	It("Should mark built-in channels as not Renameable", func(ctx SpecContext) {
		ch := &channel.Channel{
			Name:     "resolver_builtin_ch",
			Virtual:  true,
			DataType: telem.Float32T,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Declare(ctx, ch)
		})).To(Succeed())

		sym := MustSucceed(
			resolver.New(svc, db, nil).Resolve(ctx, "resolver_builtin_ch"),
		)
		Expect(sym.Renameable).To(BeFalse())
	})

	It("Should keep the partial matches of a search when a built-in channel matches "+
		"every word", func(ctx SpecContext) {
		builtin := channel.Channel{
			Name:     "persimmon_mangosteen",
			Virtual:  true,
			DataType: telem.Float32T,
		}
		partial := channel.Channel{
			Name:     "persimmon",
			Virtual:  true,
			DataType: telem.Float32T,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := svc.NewWriter(tx)
			if err := w.Declare(ctx, &builtin); err != nil {
				return err
			}
			return w.Create(ctx, &partial)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				w := svc.NewWriter(tx)
				if err := w.Delete(ctx, partial.Key(), false); err != nil {
					return err
				}
				return w.Delete(ctx, builtin.Key(), true)
			})).To(Succeed())
		})
		Expect(resolver.New(svc, db, nil).Search(ctx, "persimmon mangosteen")).
			To(ConsistOf(HaveField("ID", int(partial.Key()))))
	})

	It("Should resolve a channel by key", func(ctx SpecContext) {
		ch := &channel.Channel{
			Name:     "resolver_key_test_ch",
			Virtual:  true,
			DataType: telem.Int64T,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, ch)
		})).To(Succeed())

		sym := MustSucceed(
			resolver.New(svc, db, nil).ResolveKey(ctx, uint32(ch.Key())),
		)
		Expect(sym.Name).To(Equal("resolver_key_test_ch"))
		Expect(sym.Kind).To(Equal(symbol.KindChannel))
		Expect(sym.Type).To(Equal(types.Chan(types.I64())))
	})

	It("Should not resolve digits as a key", func(ctx SpecContext) {
		keyed := &channel.Channel{
			Name:     "resolver_digits_keyed",
			Virtual:  true,
			DataType: telem.Int64T,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, keyed)
		})).To(Succeed())
		digits := strconv.Itoa(int(keyed.Key()))
		Expect(resolver.New(svc, db, nil).Resolve(ctx, digits)).Error().
			To(MatchError(query.ErrNotFound))
	})

	It("Should return an error for a nonexistent symbol", func(ctx SpecContext) {
		Expect(resolver.New(svc, db, nil).Resolve(ctx, "does_not_exist_anywhere")).
			Error().To(MatchError(query.ErrNotFound))
	})

	Describe("Filters", func() {
		var visible, hidden channel.Channel
		hide := func() func(context.Context) (func(resource.ID) bool, error) {
			return func(context.Context) (func(resource.ID) bool, error) {
				return func(id resource.ID) bool { return id != hidden.ResourceID() }, nil
			}
		}
		BeforeEach(func(ctx SpecContext) {
			visible = channel.Channel{
				Name:     "resolver_filter_visible",
				Virtual:  true,
				DataType: telem.Float32T,
			}
			hidden = channel.Channel{
				Name:     "resolver_filter_hidden",
				Virtual:  true,
				DataType: telem.Float32T,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				w := svc.NewWriter(tx)
				if err := w.Create(ctx, &visible); err != nil {
					return err
				}
				return w.Create(ctx, &hidden)
			})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					w := svc.NewWriter(tx)
					if err := w.Delete(ctx, visible.Key(), false); err != nil {
						return err
					}
					return w.Delete(ctx, hidden.Key(), false)
				})).To(Succeed())
			})
		})

		It("Should not resolve a hidden channel by name", func(ctx SpecContext) {
			r := resolver.NewSubject(svc, db, nil, hide())
			Expect(r.Resolve(ctx, hidden.Name)).Error().
				To(MatchError(query.ErrNotFound))
			Expect(r.Resolve(ctx, visible.Name)).
				To(HaveField("ID", int(visible.Key())))
		})

		It("Should not resolve a hidden channel by key", func(ctx SpecContext) {
			r := resolver.NewSubject(svc, db, nil, hide())
			Expect(r.ResolveKey(ctx, uint32(hidden.Key()))).Error().
				To(MatchError(query.ErrNotFound))
			Expect(r.ResolveKey(ctx, uint32(visible.Key()))).
				To(HaveField("ID", int(visible.Key())))
		})

		It("Should leave a hidden channel out of search", func(ctx SpecContext) {
			Eventually(func(g Gomega) {
				g.Expect(resolver.New(svc, db, nil).Search(ctx, "resolver_filter")).
					To(ContainElements(
						HaveField("ID", int(visible.Key())),
						HaveField("ID", int(hidden.Key())),
					))
			}).Should(Succeed())
			Expect(
				resolver.NewSubject(svc, db, nil, hide()).
					Search(ctx, "resolver_filter"),
			).
				To(SatisfyAll(
					ContainElement(HaveField("ID", int(visible.Key()))),
					Not(ContainElement(HaveField("ID", int(hidden.Key())))),
				))
		})

		It("Should keep the visible partial matches of a search when a hidden channel "+
			"matches every word", func(ctx SpecContext) {
			full := channel.Channel{
				Name:     "resolver_filter_hidden_persimmon",
				Virtual:  true,
				DataType: telem.Float32T,
			}
			Create(ctx, db, svc, &full)
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Delete(ctx, full.Key(), false)
				})).To(Succeed())
			})
			r := resolver.NewSubject(svc, db, nil, func(
				context.Context,
			) (func(resource.ID) bool, error) {
				return func(id resource.ID) bool { return id != full.ResourceID() }, nil
			})
			Expect(r.Search(ctx, "resolver persimmon")).To(SatisfyAll(
				ContainElement(HaveField("ID", int(visible.Key()))),
				Not(ContainElement(HaveField("ID", int(full.Key())))),
			))
		})

		It("Should return the error of the access check", func(ctx SpecContext) {
			errAccess := errors.New("access check failed")
			r := resolver.NewSubject(svc, db, nil, func(
				context.Context,
			) (func(resource.ID) bool, error) {
				return nil, errAccess
			})
			Expect(r.Resolve(ctx, visible.Name)).Error().To(MatchError(errAccess))
			Expect(r.Search(ctx, "resolver_filter")).Error().To(MatchError(errAccess))
		})
	})

	Context("Bare names in folders", Ordered, func() {
		var (
			db     *gorp.DB
			svc    *channel.Service
			groups *group.Service
			folder group.Group
		)
		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			node := testutil.NewNode(ctx)
			db = node.DB
			svc, groups = openService(ctx, node)
			folder = MustSucceed(
				groups.CreateOrRetrieve(ctx, "Stand A", resource.TypeChannel),
			)
		})
		create := func(ctx SpecContext, name string, g *group.Key) channel.Channel {
			GinkgoHelper()
			ch := channel.Channel{
				Name:     name,
				DataType: telem.Float32T,
				Virtual:  true,
				Group:    g,
			}
			Create(ctx, db, svc, &ch)
			return ch
		}

		It("Should resolve a channel in a folder by its path but not by its name",
			func(ctx SpecContext) {
				ch := create(ctx, UniqueChannelName(), &folder.Key)
				r := resolver.New(svc, db, nil)
				Expect(r.Resolve(ctx, ch.Name)).Error().To(SatisfyAll(
					MatchError(query.ErrNotFound),
					MatchError(ContainSubstring(`no channel at "`+ch.Name+`"`)),
				))
				Expect(r.Resolve(ctx, folder.Name+"."+ch.Name)).
					To(HaveField("ID", int(ch.Key())))
			},
		)

		It("Should resolve by key a channel that the subject can see in a folder "+
			"that it cannot", func(ctx SpecContext) {
			ch := create(ctx, UniqueChannelName(), &folder.Key)
			r := resolver.NewSubject(svc, db, nil, func(
				context.Context,
			) (func(resource.ID) bool, error) {
				return func(id resource.ID) bool {
					return id != folder.ResourceID()
				}, nil
			})
			Expect(r.Resolve(ctx, folder.Name+"."+ch.Name)).Error().
				To(MatchError(query.ErrNotFound))
			Expect(r.ResolveKey(ctx, uint32(ch.Key()))).
				To(HaveField("ID", int(ch.Key())))
		})

		It("Should resolve a name to the top-level channel of that name", func(
			ctx SpecContext,
		) {
			name := UniqueChannelName()
			top := create(ctx, name, nil)
			create(ctx, name, &folder.Key)
			Expect(resolver.New(svc, db, nil).Resolve(ctx, name)).
				To(HaveField("ID", int(top.Key())))
		})
	})
	It("Should resolve a channel created through the service by name", func(
		ctx SpecContext,
	) {
		ch := channel.Channel{
			Name:     "arc_resolver_by_name",
			DataType: telem.Float32T,
			Virtual:  true,
		}
		Create(ctx, db, svc, &ch)
		sym := MustSucceed(resolver.New(svc, db, nil).Resolve(ctx, ch.Name))
		Expect(sym.Name).To(Equal(ch.Name))
		Expect(sym.ID).To(Equal(int(ch.Key())))
	})

	It("Should fuzzy-search channels by name", func(ctx SpecContext) {
		ch := channel.Channel{
			Name:     "catalina",
			DataType: telem.Float32T,
			Virtual:  true,
		}
		Create(ctx, db, svc, &ch)
		Expect(resolver.New(svc, db, nil).Search(ctx, ch.Name)).
			To(ContainElement(HaveField("Name", ch.Name)))
	})
})

var _ = Describe("NewConsistent", func() {
	var ch *channel.Channel
	BeforeEach(func(ctx SpecContext) {
		ch = &channel.Channel{
			Name:     "consistent_resolver_ch",
			Virtual:  true,
			DataType: telem.Float32T,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, ch)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, ch.Key(), false)
			})).To(Succeed())
		})
	})

	It(
		"Should resolve a renamed channel by the name it first had",
		func(ctx SpecContext) {
			r := resolver.NewConsistent(resolver.New(svc, db, nil))
			Expect(r.Resolve(ctx, "consistent_resolver_ch")).
				To(HaveField("ID", int(ch.Key())))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Rename(
					ctx, ch.Key(), "consistent_resolver_ch_renamed", false,
				)
			})).To(Succeed())
			Expect(r.Resolve(ctx, "consistent_resolver_ch")).
				To(HaveField("ID", int(ch.Key())))
		},
	)

	It(
		"Should keep reporting a missing name after it is created",
		func(ctx SpecContext) {
			r := resolver.NewConsistent(resolver.New(svc, db, nil))
			Expect(r.Resolve(ctx, "consistent_resolver_later")).Error().
				To(MatchError(query.ErrNotFound))
			later := &channel.Channel{
				Name:     "consistent_resolver_later",
				Virtual:  true,
				DataType: telem.Float32T,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, later)
			})).To(Succeed())
			DeferCleanup(func(ctx SpecContext) {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Delete(ctx, later.Key(), false)
				})).To(Succeed())
			})
			Expect(r.Resolve(ctx, "consistent_resolver_later")).Error().
				To(MatchError(query.ErrNotFound))
			Expect(resolver.NewConsistent(resolver.New(svc, db, nil)).
				Resolve(ctx, "consistent_resolver_later")).
				To(HaveField("ID", int(later.Key())))
		},
	)

	It("Should resolve a renamed channel by key the way it first did", func(
		ctx SpecContext,
	) {
		r := resolver.NewConsistent(resolver.New(svc, db, nil))
		Expect(r.ResolveKey(ctx, uint32(ch.Key()))).
			To(HaveField("Name", "consistent_resolver_ch"))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Rename(
				ctx, ch.Key(), "consistent_resolver_ch_by_key", false,
			)
		})).To(Succeed())
		Expect(r.ResolveKey(ctx, uint32(ch.Key()))).
			To(HaveField("Name", "consistent_resolver_ch"))
		Expect(resolver.NewConsistent(resolver.New(svc, db, nil)).
			ResolveKey(ctx, uint32(ch.Key()))).
			To(HaveField("Name", "consistent_resolver_ch_by_key"))
	})

	It("Should return a separate symbol for each lookup", func(ctx SpecContext) {
		r := resolver.NewConsistent(resolver.New(svc, db, nil))
		first := MustSucceed(r.Resolve(ctx, "consistent_resolver_ch"))
		first.Name = "changed"
		Expect(r.Resolve(ctx, "consistent_resolver_ch")).
			To(HaveField("Name", "consistent_resolver_ch"))
	})

	It("Should resolve the same name from many goroutines", func(ctx SpecContext) {
		r := resolver.NewConsistent(resolver.New(svc, db, nil))
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				defer GinkgoRecover()
				Expect(r.Resolve(ctx, "consistent_resolver_ch")).
					To(HaveField("ID", int(ch.Key())))
				Expect(r.Resolve(ctx, "consistent_resolver_missing")).Error().
					To(MatchError(query.ErrNotFound))
			})
		}
		wg.Wait()
	})

	It("Should search through the wrapped resolver", func(ctx SpecContext) {
		r := resolver.NewConsistent(resolver.New(svc, db, nil))
		Eventually(func(g Gomega) {
			g.Expect(r.Search(ctx, "consistent_resolver")).
				To(ContainElement(HaveField("ID", int(ch.Key()))))
		}).Should(Succeed())
	})
})
