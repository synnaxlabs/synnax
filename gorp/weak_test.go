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
	"context"
	"slices"
	"strconv"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

type weakChannel struct{ Key uint32 }

func (c weakChannel) GorpKey() uint32 { return c.Key }

type weakSymbol struct {
	Key      string
	Channels []uint32
}

func (s weakSymbol) GorpKey() string { return s.Key }

type weakNote struct {
	Key    string
	Target *gorp.Target
}

func (n weakNote) GorpKey() string { return n.Key }

const weakTag uint8 = 7

func newWeakChannelsRef() *gorp.KeyReference[string, *weakSymbol, uint32] {
	return gorp.NewKeyReference(gorp.KeyReferenceConfig[string, *weakSymbol, uint32]{
		Name:     "channels",
		Table:    "channel",
		OnDelete: gorp.Weak,
		Kind:     gorp.Use,
		Tag:      weakTag,
		Targets:  func(s **weakSymbol) []uint32 { return (*s).Channels },
		Locate: func(s **weakSymbol, k uint32) []string {
			if i := slices.Index((*s).Channels, k); i >= 0 {
				return []string{"channels", strconv.Itoa(i)}
			}
			return nil
		},
		Detach: func(s **weakSymbol, k uint32) {
			(*s).Channels = slices.DeleteFunc(
				slices.Clone((*s).Channels),
				func(v uint32) bool { return v == k },
			)
		},
		Retarget: func(
			_ context.Context,
			_ gorp.Tx,
			s **weakSymbol,
			to map[uint32]uint32,
		) error {
			(*s).Channels = gorp.RetargetEach(
				slices.Clone((*s).Channels),
				to,
				func(v uint32) uint32 { return v },
				func(v *uint32, t uint32) { *v = t },
			)
			return nil
		},
	})
}

var _ = Describe("Weak reference", func() {
	var (
		db       *gorp.DB
		channels *gorp.Table[uint32, *weakChannel]
		symbols  *gorp.Table[string, *weakSymbol]
		// counter is the highest key the channel table issued.
		counter atomic.Uint32
		issued  = func(k uint32) bool { return k <= counter.Load() }
		open    = func(ctx SpecContext) {
			GinkgoHelper()
			db = DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
			StartRun(db.Run)
			channels = MustOpen(
				gorp.OpenTable(ctx, gorp.TableConfig[uint32, *weakChannel]{
					DB:     db,
					Name:   "channel",
					Issued: issued,
				}),
			)
			symbols = MustOpen(
				gorp.OpenTable(ctx, gorp.TableConfig[string, *weakSymbol]{
					DB:   db,
					Name: "symbol",
					References: []gorp.Reference[string, *weakSymbol]{
						newWeakChannelsRef(),
					},
				}),
			)
		}
		createChannel = func(ctx SpecContext, k uint32) {
			GinkgoHelper()
			counter.Store(max(counter.Load(), k))
			Expect(channels.NewCreate().Entry(new(&weakChannel{Key: k})).Exec(ctx, db)).
				To(Succeed())
		}
		deleteChannel = func(ctx SpecContext, k uint32) {
			GinkgoHelper()
			Expect(channels.NewDelete().
				Where(gorp.MatchKeys[uint32, *weakChannel](k)).
				Exec(ctx, db)).To(Succeed())
		}
		retrieveSymbol = func(ctx SpecContext, k string) *weakSymbol {
			GinkgoHelper()
			var s *weakSymbol
			Expect(symbols.NewRetrieve().
				Where(gorp.MatchKeys[string, *weakSymbol](k)).
				Entry(&s).
				Exec(ctx, db)).To(Succeed())
			return s
		}
	)

	BeforeEach(func() { counter.Store(0) })

	Describe("Delete", func() {
		BeforeEach(func(ctx SpecContext) { open(ctx) })

		It("Should keep the holder and the deleted key", func(ctx SpecContext) {
			createChannel(ctx, 1)
			createChannel(ctx, 2)
			Expect(symbols.NewCreate().
				Entry(new(&weakSymbol{Key: "a", Channels: []uint32{1, 2}})).
				Exec(ctx, db)).To(Succeed())
			deleteChannel(ctx, 1)
			Expect(retrieveSymbol(ctx, "a").Channels).To(Equal([]uint32{1, 2}))
		})

		It("Should keep the holder in the dependents of the deleted key", func(
			ctx SpecContext,
		) {
			createChannel(ctx, 1)
			Expect(symbols.NewCreate().
				Entry(new(&weakSymbol{Key: "a", Channels: []uint32{1}})).
				Exec(ctx, db)).To(Succeed())
			deleteChannel(ctx, 1)
			Expect(channels.Dependents(ctx, db, 1)).To(Equal([]gorp.Dependent{{
				Holder:    gorp.Target{Table: "symbol", Key: "a"},
				Reference: "channels",
				Kind:      gorp.Use,
				Tag:       weakTag,
			}}))
		})
	})

	Describe("Delete with Held", func() {
		BeforeEach(func(ctx SpecContext) { open(ctx) })

		It("Should fail on a Delete that no table built", func(ctx SpecContext) {
			Expect(gorp.NewDelete[uint32, *weakChannel]().
				Where(gorp.MatchKeys[uint32, *weakChannel](1)).
				Held(func(context.Context, gorp.Tx, *weakChannel, []gorp.Dependent) error {
					return nil
				}).
				Exec(ctx, db)).To(MatchError(ContainSubstring("Held needs a Delete")))
		})

		type call struct {
			entry *weakChannel
			held  []gorp.Dependent
		}
		deleteHeld := func(
			ctx SpecContext,
			planned bool,
			fail error,
			keys ...uint32,
		) ([]call, error) {
			GinkgoHelper()
			var calls []call
			err := db.WithTx(ctx, func(tx gorp.Tx) error {
				d := channels.NewDelete().
					Where(gorp.MatchKeys[uint32, *weakChannel](keys...)).
					Held(func(_ context.Context, htx gorp.Tx, e *weakChannel, held []gorp.Dependent) error {
						Expect(htx).To(BeIdenticalTo(tx))
						calls = append(calls, call{entry: e, held: held})
						return fail
					})
				if planned {
					d = d.Planned(MustSucceed(channels.PlanDelete(ctx, tx, keys)))
				}
				return d.Exec(ctx, tx)
			})
			return calls, err
		}
		held := []gorp.Dependent{{
			Holder:    gorp.Target{Table: "symbol", Key: "s"},
			Reference: "channels",
			Kind:      gorp.Use,
			Tag:       weakTag,
		}}

		DescribeTable("Should call f with each held entry and its holders",
			func(ctx SpecContext, planned bool) {
				createChannel(ctx, 1)
				createChannel(ctx, 2)
				Expect(symbols.NewCreate().
					Entry(new(&weakSymbol{Key: "s", Channels: []uint32{1}})).
					Exec(ctx, db)).To(Succeed())
				Expect(deleteHeld(ctx, planned, nil, 1, 2)).
					To(Equal([]call{{entry: &weakChannel{Key: 1}, held: held}}))
				Expect(channels.NewRetrieve().Count(ctx, db)).To(Equal(0))
			},
			Entry("walking the references", false),
			Entry("from a plan", true),
		)

		It("Should fail the delete and keep the entry when f fails", func(
			ctx SpecContext,
		) {
			createChannel(ctx, 1)
			Expect(symbols.NewCreate().
				Entry(new(&weakSymbol{Key: "s", Channels: []uint32{1}})).
				Exec(ctx, db)).To(Succeed())
			calls, err := deleteHeld(ctx, false, validate.ErrValidation, 1)
			Expect(err).To(MatchError(validate.ErrValidation))
			Expect(calls).To(HaveLen(1))
			Expect(channels.NewRetrieve().Count(ctx, db)).To(Equal(1))
		})

		It("Should not call f when nothing holds the entries", func(ctx SpecContext) {
			createChannel(ctx, 1)
			Expect(deleteHeld(ctx, false, nil, 1)).To(BeEmpty())
		})

		DescribeTable(
			"Should leave out a holder that the transaction changes after the plan",
			func(ctx SpecContext, change func(SpecContext, gorp.Tx) error) {
				createChannel(ctx, 1)
				Expect(symbols.NewCreate().
					Entry(new(&weakSymbol{Key: "s", Channels: []uint32{1}})).
					Exec(ctx, db)).To(Succeed())
				var calls []call
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					effects := MustSucceed(channels.PlanDelete(ctx, tx, []uint32{1}))
					if err := change(ctx, tx); err != nil {
						return err
					}
					return channels.NewDelete().
						Where(gorp.MatchKeys[uint32, *weakChannel](1)).
						Planned(effects).
						Held(func(
							_ context.Context,
							_ gorp.Tx,
							e *weakChannel,
							held []gorp.Dependent,
						) error {
							calls = append(calls, call{entry: e, held: held})
							return nil
						}).
						Exec(ctx, tx)
				})).To(Succeed())
				Expect(calls).To(BeEmpty())
			},
			Entry("a delete of the holder", func(ctx SpecContext, tx gorp.Tx) error {
				return symbols.NewDelete().
					Where(gorp.MatchKeys[string, *weakSymbol]("s")).
					Exec(ctx, tx)
			}),
			Entry(
				"a write that drops the link",
				func(ctx SpecContext, tx gorp.Tx) error {
					return symbols.NewCreate().
						Entry(new(&weakSymbol{Key: "s"})).
						Exec(ctx, tx)
				},
			),
		)
	})

	Describe("Retarget", func() {
		BeforeEach(func(ctx SpecContext) {
			open(ctx)
			createChannel(ctx, 1)
			createChannel(ctx, 2)
			Expect(symbols.NewCreate().
				Entry(new(&weakSymbol{Key: "a", Channels: []uint32{1}})).
				Exec(ctx, db)).To(Succeed())
			deleteChannel(ctx, 1)
		})

		It("Should move the holders of a deleted key with RetargetFromMissing", func(
			ctx SpecContext,
		) {
			Expect(channels.Retarget(
				ctx,
				db,
				map[uint32]uint32{1: 2},
				gorp.RetargetFromMissing(),
			)).To(Succeed())
			Expect(retrieveSymbol(ctx, "a").Channels).To(Equal([]uint32{2}))
			Expect(channels.Dependents(ctx, db, 2)).
				To(ConsistOf(HaveField("Holder", gorp.Target{Table: "symbol", Key: "a"})))
		})

		It("Should refuse a deleted key without RetargetFromMissing", func(
			ctx SpecContext,
		) {
			Expect(channels.Retarget(ctx, db, map[uint32]uint32{1: 2})).To(And(
				MatchError(query.ErrNotFound),
				MatchError(ContainSubstring("channel 1 does not exist")),
			))
			Expect(retrieveSymbol(ctx, "a").Channels).To(Equal([]uint32{1}))
		})

		It("Should refuse a missing target with RetargetFromMissing", func(
			ctx SpecContext,
		) {
			Expect(channels.Retarget(
				ctx,
				db,
				map[uint32]uint32{1: 3},
				gorp.RetargetFromMissing(),
			)).To(And(
				MatchError(query.ErrNotFound),
				MatchError(ContainSubstring("channel 3 does not exist")),
			))
			Expect(retrieveSymbol(ctx, "a").Channels).To(Equal([]uint32{1}))
		})
	})

	Describe("Dependents through an ended transaction", func() {
		BeforeEach(func(ctx SpecContext) { open(ctx) })

		It(
			"Should refuse them even when nothing holds the table",
			func(ctx SpecContext) {
				createChannel(ctx, 1)
				tx := db.OpenTx()
				Expect(tx.Close()).To(Succeed())
				Expect(channels.Dependents(ctx, tx, 1)).Error().
					To(MatchError("[gorp] - the transaction has ended"))
			},
		)
	})

	Describe("Write", func() {
		BeforeEach(func(ctx SpecContext) { open(ctx) })

		It("Should accept a key that was issued and deleted", func(ctx SpecContext) {
			createChannel(ctx, 1)
			deleteChannel(ctx, 1)
			Expect(symbols.NewCreate().
				Entry(new(&weakSymbol{Key: "a", Channels: []uint32{1}})).
				Exec(ctx, db)).To(Succeed())
			Expect(retrieveSymbol(ctx, "a").Channels).To(Equal([]uint32{1}))
		})

		It("Should reject a key that was never issued at its position", func(
			ctx SpecContext,
		) {
			createChannel(ctx, 1)
			Expect(symbols.NewCreate().
				Entry(new(&weakSymbol{Key: "a", Channels: []uint32{1, 2}})).
				Exec(ctx, db)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError("channels.1: channel 2 was never issued: validation error"),
			))
		})

		It("Should check a target reference against Issued", func(ctx SpecContext) {
			notes := MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *weakNote]{
				DB:   db,
				Name: "note",
				References: []gorp.Reference[string, *weakNote]{
					gorp.NewTargetReference(
						gorp.TargetReferenceConfig[string, *weakNote]{
							Name:     "target",
							Tables:   []string{"channel"},
							OnDelete: gorp.Weak,
							Kind:     gorp.Use,
							Targets: func(n **weakNote) []gorp.Target {
								if (*n).Target == nil {
									return nil
								}
								return []gorp.Target{*(*n).Target}
							},
						},
					),
				},
			}))
			createChannel(ctx, 1)
			deleteChannel(ctx, 1)
			Expect(notes.NewCreate().
				Entry(new(&weakNote{Key: "a", Target: &gorp.Target{Table: "channel", Key: "1"}})).
				Exec(ctx, db)).To(Succeed())
			Expect(notes.NewCreate().
				Entry(new(&weakNote{Key: "b", Target: &gorp.Target{Table: "channel", Key: "2"}})).
				Exec(ctx, db),
			).To(MatchError(ContainSubstring("channel 2 was never issued")))
		})
	})

	Describe("DropDangling", func() {
		BeforeEach(func(ctx SpecContext) { open(ctx) })

		It("Should keep a deleted key", func(ctx SpecContext) {
			createChannel(ctx, 1)
			deleteChannel(ctx, 1)
			s := &weakSymbol{Key: "a", Channels: []uint32{1}}
			Expect(symbols.DropDangling(ctx, db, &s)).To(BeFalse())
			Expect(s.Channels).To(Equal([]uint32{1}))
		})

		It("Should drop a key that was never issued", func(ctx SpecContext) {
			createChannel(ctx, 1)
			deleteChannel(ctx, 1)
			never := counter.Load() + 1
			s := &weakSymbol{Key: "a", Channels: []uint32{1, never}}
			Expect(symbols.DropDangling(ctx, db, &s)).To(BeTrue())
			Expect(s.Channels).To(Equal([]uint32{1}))
		})
	})

	Describe("Registration", func() {
		BeforeEach(func() {
			db = DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
			StartRun(db.Run)
		})

		It("Should reject a holder whose open target table has no Issued", func(
			ctx SpecContext,
		) {
			MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[uint32, *weakChannel]{
				DB:   db,
				Name: "channel",
			}))
			Expect(gorp.OpenTable(ctx, gorp.TableConfig[string, *weakSymbol]{
				DB:   db,
				Name: "symbol",
				References: []gorp.Reference[string, *weakSymbol]{
					newWeakChannelsRef(),
				},
			})).Error().To(MatchError(
				`[gorp] - weak reference channels of table "symbol" points at ` +
					`table "channel", which has no Issued`,
			))
		})

		It(
			"Should reject a target table with no Issued that opens after the holder",
			func(
				ctx SpecContext,
			) {
				MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *weakSymbol]{
					DB:   db,
					Name: "symbol",
					References: []gorp.Reference[string, *weakSymbol]{
						newWeakChannelsRef(),
					},
				}))
				Expect(gorp.OpenTable(ctx, gorp.TableConfig[uint32, *weakChannel]{
					DB:   db,
					Name: "channel",
				})).Error().To(MatchError(
					`[gorp] - weak reference channels of table "symbol" points at ` +
						`table "channel", which has no Issued`,
				))
			},
		)

		It(
			"Should free the holder's name after a rejected open",
			func(ctx SpecContext) {
				MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[uint32, *weakChannel]{
					DB:   db,
					Name: "channel",
				}))
				Expect(gorp.OpenTable(ctx, gorp.TableConfig[string, *weakSymbol]{
					DB:   db,
					Name: "symbol",
					References: []gorp.Reference[string, *weakSymbol]{
						newWeakChannelsRef(),
					},
				})).Error().To(MatchError(ContainSubstring("which has no Issued")))
				MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *weakSymbol]{
					DB:   db,
					Name: "symbol",
				}))
			},
		)
	})
})

// cascadeNode is deleted with the node it names as its parent.
type cascadeNode struct {
	Key    uint32
	Parent uint32
}

func (n cascadeNode) GorpKey() uint32 { return n.Key }

// cascadeMark holds a node through a Weak reference, and is deleted with the node it
// names as its owner.
type cascadeMark struct {
	Key   string
	Node  uint32
	Owner uint32
}

func (m cascadeMark) GorpKey() string { return m.Key }

var _ = Describe("Held through cascades", func() {
	var (
		db    *gorp.DB
		nodes *gorp.Table[uint32, *cascadeNode]
		marks *gorp.Table[string, *cascadeMark]
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
		StartRun(db.Run)
		nodes = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[uint32, *cascadeNode]{
			DB:     db,
			Name:   "cascade_node",
			Issued: func(uint32) bool { return true },
			References: []gorp.Reference[uint32, *cascadeNode]{
				gorp.NewKeyReference(
					gorp.KeyReferenceConfig[uint32, *cascadeNode, uint32]{
						Name:     "parent",
						Table:    "cascade_node",
						OnDelete: gorp.Cascade,
						Kind:     gorp.Place,
						Targets: func(n **cascadeNode) []uint32 {
							if (*n).Parent == 0 {
								return nil
							}
							return []uint32{(*n).Parent}
						},
					},
				),
			},
		}))
		marks = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *cascadeMark]{
			DB:   db,
			Name: "cascade_mark",
			References: []gorp.Reference[string, *cascadeMark]{
				gorp.NewKeyReference(
					gorp.KeyReferenceConfig[string, *cascadeMark, uint32]{
						Name:     "node",
						Table:    "cascade_node",
						OnDelete: gorp.Weak,
						Kind:     gorp.Use,
						Targets: func(m **cascadeMark) []uint32 {
							return []uint32{(*m).Node}
						},
					},
				),
				gorp.NewKeyReference(
					gorp.KeyReferenceConfig[string, *cascadeMark, uint32]{
						Name:     "owner",
						Table:    "cascade_node",
						OnDelete: gorp.Cascade,
						Kind:     gorp.Place,
						Targets: func(m **cascadeMark) []uint32 {
							if (*m).Owner == 0 {
								return nil
							}
							return []uint32{(*m).Owner}
						},
					},
				),
			},
		}))
	})

	create := func(ctx SpecContext, ns []*cascadeNode, ms []*cascadeMark) {
		GinkgoHelper()
		Expect(nodes.NewCreate().Entries(&ns).Exec(ctx, db)).To(Succeed())
		Expect(marks.NewCreate().Entries(&ms).Exec(ctx, db)).To(Succeed())
	}

	// deleteRoot deletes node 1 in one transaction. With planned, it plans the delete
	// first, then runs before, then applies the plan. With held, it records each entry
	// that Held passes to f.
	deleteRoot := func(
		ctx SpecContext,
		planned, held bool,
		before func(tx gorp.Tx) error,
	) ([]uint32, error) {
		var called []uint32
		err := db.WithTx(ctx, func(tx gorp.Tx) error {
			var effects gorp.DeleteEffects
			if planned {
				var err error
				if effects, err = nodes.PlanDelete(ctx, tx, []uint32{1}); err != nil {
					return err
				}
			}
			if before != nil {
				if err := before(tx); err != nil {
					return err
				}
			}
			d := nodes.NewDelete().Where(gorp.MatchKeys[uint32, *cascadeNode](1))
			if held {
				d = d.Held(func(
					_ context.Context,
					_ gorp.Tx,
					n *cascadeNode,
					_ []gorp.Dependent,
				) error {
					called = append(called, n.Key)
					return nil
				})
			}
			if planned {
				d = d.Planned(effects)
			}
			return d.Exec(ctx, tx)
		})
		return called, err
	}

	DescribeTable("Should call f for no cascaded entry whose only Weak holder the "+
		"same delete removes",
		func(ctx SpecContext, planned bool) {
			create(
				ctx,
				[]*cascadeNode{{Key: 1}, {Key: 2, Parent: 1}},
				[]*cascadeMark{{Key: "m", Node: 2, Owner: 1}},
			)
			called := MustSucceed(deleteRoot(ctx, planned, true, nil))
			Expect(marks.NewRetrieve().Count(ctx, db)).To(Equal(0))
			Expect(called).To(BeEmpty(),
				"mark m goes in the same delete, so nothing holds node 2 after it, "+
					"and a plan of the same delete calls f for nothing")
		},
		Entry("walking the references", false),
		Entry("from a plan", true),
	)

	DescribeTable("Should apply a plan after the transaction removed a cascaded entry",
		func(ctx SpecContext, held bool) {
			create(
				ctx,
				[]*cascadeNode{{Key: 1}, {Key: 2, Parent: 1}},
				[]*cascadeMark{{Key: "m", Node: 2}},
			)
			Expect(deleteRoot(ctx, true, held, func(tx gorp.Tx) error {
				return nodes.NewDelete().
					Where(gorp.MatchKeys[uint32, *cascadeNode](2)).
					Exec(ctx, tx)
			})).Error().ToNot(HaveOccurred())
			Expect(nodes.NewRetrieve().Count(ctx, db)).To(Equal(0))
		},
		Entry("without Held", false),
		Entry("with Held", true),
	)

	It("Should call f with the cascaded entries in key order", func(ctx SpecContext) {
		create(
			ctx,
			[]*cascadeNode{{Key: 1}, {Key: 9, Parent: 1}, {Key: 10, Parent: 1}},
			[]*cascadeMark{{Key: "a", Node: 9}, {Key: "b", Node: 10}},
		)
		Expect(deleteRoot(ctx, false, true, nil)).To(Equal([]uint32{9, 10}))
	})
})

// heldNode is deleted with the node it names as its parent.
type heldNode struct {
	Key    uint32
	Parent uint32
}

func (n heldNode) GorpKey() uint32 { return n.Key }

// heldSymbol holds a node through a Weak reference.
type heldSymbol struct {
	Key  string
	Node uint32
}

func (s heldSymbol) GorpKey() string { return s.Key }

var _ = Describe("Held with a cascaded holder", func() {
	var (
		db      *gorp.DB
		nodes   *gorp.Table[uint32, *heldNode]
		symbols *gorp.Table[string, *heldSymbol]
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
		StartRun(db.Run)
		nodes = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[uint32, *heldNode]{
			DB:     db,
			Name:   "node",
			Issued: func(uint32) bool { return true },
			References: []gorp.Reference[uint32, *heldNode]{
				gorp.NewKeyReference(gorp.KeyReferenceConfig[uint32, *heldNode, uint32]{
					Name:     "parent",
					Table:    "node",
					OnDelete: gorp.Cascade,
					Kind:     gorp.Place,
					Targets: func(n **heldNode) []uint32 {
						if (*n).Parent == 0 {
							return nil
						}
						return []uint32{(*n).Parent}
					},
				}),
			},
		}))
		symbols = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[string, *heldSymbol]{
			DB:   db,
			Name: "symbol",
			References: []gorp.Reference[string, *heldSymbol]{
				gorp.NewKeyReference(
					gorp.KeyReferenceConfig[string, *heldSymbol, uint32]{
						Name:     "node",
						Table:    "node",
						OnDelete: gorp.Weak,
						Kind:     gorp.Use,
						Targets: func(s **heldSymbol) []uint32 {
							return []uint32{(*s).Node}
						},
					},
				),
			},
		}))
	})

	DescribeTable(
		"Should call f with an entry of the table that a cascade removes and a Weak "+
			"reference holds",
		func(ctx SpecContext, planned bool) {
			Expect(nodes.NewCreate().
				Entries(&[]*heldNode{{Key: 1}, {Key: 2, Parent: 1}}).
				Exec(ctx, db)).To(Succeed())
			Expect(symbols.NewCreate().
				Entry(new(&heldSymbol{Key: "s", Node: 2})).
				Exec(ctx, db)).To(Succeed())
			var called []uint32
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				d := nodes.NewDelete().
					Where(gorp.MatchKeys[uint32, *heldNode](1)).
					Held(func(
						_ context.Context,
						_ gorp.Tx,
						n *heldNode,
						_ []gorp.Dependent,
					) error {
						called = append(called, n.Key)
						return nil
					})
				if planned {
					d = d.Planned(MustSucceed(nodes.PlanDelete(ctx, tx, []uint32{1})))
				}
				return d.Exec(ctx, tx)
			})).To(Succeed())
			Expect(nodes.NewRetrieve().Count(ctx, db)).To(Equal(0))
			Expect(called).To(Equal([]uint32{2}),
				"node 2 was removed by the cascade and symbol s holds it")
		},
		Entry("walking the references", false),
		Entry("from a plan", true),
	)
})
