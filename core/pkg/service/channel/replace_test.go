// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

// fixedHolder holds a channel through a weak link that no retarget can move.
type fixedHolder struct {
	Key     string
	Channel channel.Key
}

func (h fixedHolder) GorpKey() string { return h.Key }

var _ = Describe("Replace", func() {
	var (
		db       *gorp.DB
		svc      *channel.Service
		displays *gorp.Table[string, *healHolder]
		bindings *gorp.Table[string, *bindingHolder]
		fixed    *gorp.Table[string, *fixedHolder]
	)
	BeforeEach(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		// The holders have no generated codec, so the store encodes with msgpack.
		db = DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
		StartRun(db.Run)
		cfg, _ := serviceConfig(ctx, testutil.NewNode(ctx), db)
		svc = MustOpen(channel.OpenService(ctx, cfg))
		displays = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *healHolder]{
			DB:   db,
			Name: "display",
			References: []gorp.Reference[string, *healHolder]{
				holderRef(func(h *healHolder) *channel.Key { return &h.Channel }),
			},
		}))
		bindings = MustOpen(
			gorp.OpenTable(ctx, gorp.TableConfig[string, *bindingHolder]{
				DB:   db,
				Name: "binding",
				References: []gorp.Reference[string, *bindingHolder]{
					holderRef(
						func(h *bindingHolder) *channel.Key { return &h.Channel },
					),
				},
			}),
		)
		fixed = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *fixedHolder]{
			DB:   db,
			Name: "fixed",
			References: []gorp.Reference[string, *fixedHolder]{
				gorp.NewKeyReference(
					gorp.KeyReferenceConfig[string, *fixedHolder, channel.Key]{
						Name:     "channel",
						Table:    "channel",
						OnDelete: gorp.Weak,
						Kind:     gorp.Use,
						Targets: func(h *fixedHolder) []channel.Key {
							return []channel.Key{h.Channel}
						},
					},
				),
			},
		}))
	})

	create := func(ctx SpecContext) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	exists := func(ctx SpecContext, k channel.Key) bool {
		GinkgoHelper()
		return MustSucceed(svc.NewRetrieve().
			Where(channel.MatchKeys(k)).
			Exists(ctx, db))
	}
	replace := func(
		ctx SpecContext,
		moves map[channel.Key]channel.Key,
		only func(gorp.ReferenceID) bool,
	) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Replace(ctx, moves, only)
		})
	}
	displaysOnly := func(id gorp.ReferenceID) bool { return id.Table == "display" }
	display := func(ctx SpecContext, k channel.Key) string {
		GinkgoHelper()
		key := UniqueChannelName()
		Expect(displays.NewCreate().
			Entry(&healHolder{Key: key, Channel: k}).
			Exec(ctx, db)).To(Succeed())
		return key
	}
	displayed := func(ctx SpecContext, key string) channel.Key {
		GinkgoHelper()
		var h healHolder
		Expect(gorp.BindValue(displays.NewRetrieve().
			Where(gorp.MatchKeys[string, *healHolder](key)), &h).
			Exec(ctx, db)).To(Succeed())
		return h.Channel
	}

	It("Should move the holders that only accepts and delete the old channel", func(
		ctx SpecContext,
	) {
		from, to := create(ctx), create(ctx)
		held := display(ctx, from.Key())
		Expect(replace(
			ctx,
			map[channel.Key]channel.Key{from.Key(): to.Key()},
			displaysOnly,
		)).To(Succeed())
		Expect(displayed(ctx, held)).To(Equal(to.Key()))
		Expect(exists(ctx, from.Key())).To(BeFalse())
		Expect(exists(ctx, to.Key())).To(BeTrue())
	})

	It("Should move the holders without a delete, except the ones to keep", func(
		ctx SpecContext,
	) {
		from, to := create(ctx), create(ctx)
		moved, kept := display(ctx, from.Key()), display(ctx, from.Key())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Retarget(
				ctx,
				map[channel.Key]channel.Key{from.Key(): to.Key()},
				displaysOnly,
				gorp.RetargetKeep(func(h gorp.Target) bool {
					return h == gorp.NewTarget("display", kept)
				}),
			)
		})).To(Succeed())
		Expect(displayed(ctx, moved)).To(Equal(to.Key()))
		Expect(displayed(ctx, kept)).To(Equal(from.Key()))
		Expect(exists(ctx, from.Key())).To(BeTrue())
	})

	It("Should leave the deleted key in a holder through a reference that only "+
		"does not accept", func(ctx SpecContext) {
		from, to := create(ctx), create(ctx)
		key := UniqueChannelName()
		Expect(bindings.NewCreate().
			Entry(&bindingHolder{Key: key, Channel: from.Key()}).
			Exec(ctx, db)).To(Succeed())
		Expect(fixed.NewCreate().
			Entry(&fixedHolder{Key: key, Channel: from.Key()}).
			Exec(ctx, db)).To(Succeed())
		Expect(replace(
			ctx,
			map[channel.Key]channel.Key{from.Key(): to.Key()},
			displaysOnly,
		)).To(Succeed())
		var b bindingHolder
		Expect(gorp.BindValue(bindings.NewRetrieve().
			Where(gorp.MatchKeys[string, *bindingHolder](key)), &b).
			Exec(ctx, db)).To(Succeed())
		Expect(b.Channel).To(Equal(from.Key()))
		var f fixedHolder
		Expect(gorp.BindValue(fixed.NewRetrieve().
			Where(gorp.MatchKeys[string, *fixedHolder](key)), &f).
			Exec(ctx, db)).To(Succeed())
		Expect(f.Channel).To(Equal(from.Key()))
		Expect(exists(ctx, from.Key())).To(BeFalse())
	})

	It("Should delete a channel that no record holds", func(ctx SpecContext) {
		from, to := create(ctx), create(ctx)
		Expect(replace(
			ctx,
			map[channel.Key]channel.Key{from.Key(): to.Key()},
			displaysOnly,
		)).To(Succeed())
		Expect(exists(ctx, from.Key())).To(BeFalse())
	})

	It("Should do nothing for an empty map", func(ctx SpecContext) {
		ch := create(ctx)
		Expect(replace(ctx, nil, displaysOnly)).To(Succeed())
		Expect(exists(ctx, ch.Key())).To(BeTrue())
	})

	It("Should fail for a channel that maps to itself", func(ctx SpecContext) {
		ch := create(ctx)
		Expect(replace(
			ctx,
			map[channel.Key]channel.Key{ch.Key(): ch.Key()},
			displaysOnly,
		)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("to itself")),
		))
		Expect(exists(ctx, ch.Key())).To(BeTrue())
	})

	It("Should fail when a channel in the map does not exist", func(
		ctx SpecContext,
	) {
		from, to := create(ctx), create(ctx)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Delete(ctx, to.Key(), false)
		})).To(Succeed())
		held := display(ctx, from.Key())
		Expect(replace(
			ctx,
			map[channel.Key]channel.Key{from.Key(): to.Key()},
			displaysOnly,
		)).To(MatchError(query.ErrNotFound))
		Expect(displayed(ctx, held)).To(Equal(from.Key()))
		Expect(exists(ctx, from.Key())).To(BeTrue())
	})

	It("Should fail when only accepts a reference that cannot move its holders",
		func(ctx SpecContext) {
			from, to := create(ctx), create(ctx)
			held := display(ctx, from.Key())
			Expect(fixed.NewCreate().
				Entry(&fixedHolder{Key: UniqueChannelName(), Channel: from.Key()}).
				Exec(ctx, db)).To(Succeed())
			Expect(replace(
				ctx,
				map[channel.Key]channel.Key{from.Key(): to.Key()},
				func(gorp.ReferenceID) bool { return true },
			)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("cannot retarget")),
			))
			Expect(displayed(ctx, held)).To(Equal(from.Key()))
			Expect(exists(ctx, from.Key())).To(BeTrue())
		},
	)

	It("Should fail for a built-in channel and move no holder", func(
		ctx SpecContext,
	) {
		builtin := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Declare(ctx, &builtin)
		})).To(Succeed())
		to := create(ctx)
		held := display(ctx, builtin.Key())
		Expect(replace(
			ctx,
			map[channel.Key]channel.Key{builtin.Key(): to.Key()},
			displaysOnly,
		)).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("built-in")),
		))
		Expect(displayed(ctx, held)).To(Equal(builtin.Key()))
		Expect(exists(ctx, builtin.Key())).To(BeTrue())
	})
})
