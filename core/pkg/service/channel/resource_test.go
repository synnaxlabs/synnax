// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// cspell:ignore quokkx wombax

package channel_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/search"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = DescribeTable(
	"DisplayName",
	func(ch channel.Channel, shown string) {
		Expect(channel.DisplayName(ch)).To(Equal(shown))
	},
	Entry(
		"the name",
		channel.Channel{Handle: "pt_01", Name: "Tank (psi)"},
		"Tank (psi)",
	),
	Entry("the handle with no name", channel.Channel{Handle: "pt_01"}, "pt_01"),
)

var _ = Describe("Resources", func() {
	createChannel := func(
		ctx SpecContext,
		ch channel.Channel,
		builtin bool,
	) channel.Channel {
		GinkgoHelper()
		ch.DataType, ch.Virtual = telem.Float32T, true
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if builtin {
				return svc.NewWriter(tx).Declare(ctx, &ch)
			}
			return svc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, ch.Key(), true)
			})).To(Succeed())
		})
		return ch
	}
	create := func(ctx SpecContext, name string, builtin bool) channel.Channel {
		GinkgoHelper()
		return createChannel(ctx, channel.Channel{Handle: name}, builtin)
	}

	It("Should leave built-in channels out of a search", func(ctx SpecContext) {
		create(ctx, "hydrazine", true)
		tank := create(ctx, "hydrazine_tank", false)
		Expect(MustSucceed(svc.Resources().Search(
			ctx,
			db,
			search.Query[resource.ID]{Term: "hydrazine", Limit: 1},
		)).Keys).To(Equal([]resource.ID{tank.ResourceID()}))
	})

	It("Should leave out a built-in channel whose name matches every word, "+
		"beside a full match of another type", func(ctx SpecContext) {
		createChannel(
			ctx,
			channel.Channel{Handle: "numbat_rig", Name: "quokka wombat"},
			true,
		)
		quokka := create(ctx, "quokka", false)
		wombat := create(ctx, "wombat", false)
		q := search.Query[resource.ID]{Term: "quokka wombat", Limit: 2}
		named := resource.ID{Type: resource.TypeRange, Key: "quokka wombat"}
		ranges := search.New[resource.ID]()
		ranges.Set(named, "quokka wombat")
		channels := MustSucceed(svc.Resources().Search(ctx, db, q))
		Expect(channels.Keys).To(ConsistOf(quokka.ResourceID(), wombat.ResourceID()))
		Expect(
			search.Merge(2, channels, ranges.Search(q)).Keys,
		).To(Equal([]resource.ID{named}))
	})

	It(
		"Should not let a built-in channel whose handle matches every word leave out the "+
			"channels that match only some words",
		func(ctx SpecContext) {
			// The handle of the built-in matches both words within one edit, so it
			// ranks below the channel whose name matches both words exactly.
			create(ctx, "quokkx_wombax", true)
			createChannel(
				ctx,
				channel.Channel{Handle: "koala_marker", Name: "quokka wombat"},
				false,
			)
			quokka := create(ctx, "quokka", false)
			Expect(MustSucceed(svc.Resources().Search(
				ctx,
				db,
				search.Query[resource.ID]{Term: "quokka wombat", Limit: 1},
			)).Keys).To(Equal([]resource.ID{quokka.ResourceID()}))
		},
	)

	It(
		"Should list each channel by its name, but no built-in one",
		func(ctx SpecContext) {
			hidden := create(ctx, "hydrazine", true)
			tank := create(ctx, "hydrazine_tank", false)
			listed := MustSucceed(svc.Resources().List(ctx, db, 10000, nil))
			Expect(listed).To(ContainElement(
				resource.Resource{ID: tank.ResourceID(), Name: tank.Handle},
			))
			Expect(listed).ToNot(ContainElement(HaveField("ID", hidden.ResourceID())))
		},
	)

	It("Should list a channel by its name when it has one", func(ctx SpecContext) {
		tank := createChannel(
			ctx,
			channel.Channel{Handle: "hydrazine_tank", Name: "Hydrazine tank (psi)"},
			false,
		)
		Expect(svc.Resources().List(ctx, db, 10000, nil)).To(ContainElement(
			resource.Resource{ID: tank.ResourceID(), Name: "Hydrazine tank (psi)"},
		))
	})

	It("Should find a channel by its name and by its handle", func(ctx SpecContext) {
		tank := createChannel(
			ctx,
			channel.Channel{Handle: "numbat_pt", Name: "Wallaby tank"},
			false,
		)
		for _, term := range []string{"numbat_pt", "wallaby"} {
			Expect(MustSucceed(svc.Resources().Search(
				ctx,
				db,
				search.Query[resource.ID]{Term: term, Limit: 1},
			)).Keys).To(Equal([]resource.ID{tank.ResourceID()}))
		}
	})

	It("Should mark a channel that the Core keeps, and list it", func(
		ctx SpecContext,
	) {
		node := testutil.NewNode(ctx)
		cfg, _ := serviceConfig(ctx, node, node.DB)
		cfg.Internal = func(ch channel.Channel) bool { return ch.Handle == "cpu" }
		kept := MustOpen(channel.OpenService(ctx, cfg))
		channels := []channel.Channel{
			{Handle: "cpu", DataType: telem.Float32T, Virtual: true},
			{Handle: "pt_01", DataType: telem.Float32T, Virtual: true},
		}
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return kept.NewWriter(tx).CreateMany(ctx, &channels)
		})).To(Succeed())
		cpu, pt := channels[0], channels[1]
		Expect(kept.IsInternal(cpu)).To(BeTrue())
		Expect(kept.IsInternal(pt)).To(BeFalse())
		Expect(svc.IsInternal(cpu)).To(BeFalse())
		Expect(kept.Resources().List(ctx, node.DB, 10, nil)).To(HaveLen(2))
		Expect(kept.Resources().Placed(ctx, node.DB)).To(ConsistOf(
			resource.Placed{ID: cpu.ResourceID(), Name: "cpu", Internal: true},
			resource.Placed{ID: pt.ResourceID(), Name: "pt_01"},
		))
	})

	It("Should return a validation error for a malformed key", func(ctx SpecContext) {
		Expect(svc.Resources().Retrieve(
			ctx,
			db,
			[]resource.ID{{Type: resource.TypeChannel, Key: "pump"}},
		)).Error().To(And(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("\"pump\" is not a valid channel key")),
		))
	})

	It("Should return a validation error for a key with a leading zero", func(
		ctx SpecContext,
	) {
		ch := create(ctx, "fuel", false)
		key := "0" + ch.ResourceID().Key
		Expect(svc.Resources().Retrieve(
			ctx,
			db,
			[]resource.ID{{Type: resource.TypeChannel, Key: key}},
		)).Error().To(And(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(`invalid channel key "%s"`, key)),
		))
	})

	It("Should leave out an ID that names no channel", func(ctx SpecContext) {
		ch := create(ctx, "oxidizer", false)
		missing := resource.ID{Type: resource.TypeChannel, Key: "4294967295"}
		Expect(svc.Resources().Retrieve(
			ctx,
			db,
			[]resource.ID{missing, ch.ResourceID()},
		)).To(Equal([]resource.Resource{{ID: ch.ResourceID(), Name: ch.Handle}}))
	})
})

var _ = Describe("Resource helpers", func() {
	Describe("ResourceID", func() {
		It("Should return the resource ID for the channel key", func() {
			Expect(channel.ResourceID(distchannel.NewKey(1, 2))).To(Equal(resource.ID{
				Type: "channel",
				Key:  distchannel.NewKey(1, 2).String(),
			}))
		})
	})
	Describe("KeysFromResourceIDs", func() {
		It("Should parse a list of resource IDs into a list of keys", func() {
			ids := []resource.ID{
				{Type: "channel", Key: "1"},
				{Type: "channel", Key: "2"},
			}
			Expect(channel.KeysFromResourceIDs(ids)).To(Equal(channel.Keys{1, 2}))
		})
		It("Should return an error if a key cannot be parsed", func() {
			ids := []resource.ID{
				{Type: "channel", Key: "1"},
				{Type: "channel", Key: "a"},
			}
			Expect(channel.KeysFromResourceIDs(ids)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("\"a\" is not a valid channel key")),
			))
		})
	})
	Describe("ResourceIDsFromKeys", func() {
		It("Should return the resource ID for each key", func() {
			keys := channel.Keys{distchannel.NewKey(1, 2), distchannel.NewKey(3, 4)}
			Expect(channel.ResourceIDsFromKeys(keys)).To(Equal([]resource.ID{
				channel.ResourceID(keys[0]),
				channel.ResourceID(keys[1]),
			}))
		})
	})
})

var _ = Describe("Resource", Ordered, func() {
	Describe("ResourceID", func() {
		It(
			"Should correctly return the resource.ID for the specified channel",
			func(ctx SpecContext) {
				ch := &channel.Channel{
					Handle:   UniqueChannelName(),
					DataType: telem.Int64T,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return svc.NewWriter(tx).Create(ctx, ch)
				})).To(Succeed())
				Expect(ch.ResourceID()).To(Equal(channel.ResourceID(ch.Key())))
			},
		)
	})
	Describe("ToPayload", func() {
		DescribeTable(
			"Should include the policy for concurrent writes",
			func(virtual bool, want control.Concurrency) {
				ch := channel.Channel{
					Handle:   "payload",
					DataType: telem.Float64T,
					Virtual:  virtual,
				}
				Expect(ch.ToPayload()).To(HaveKeyWithValue("concurrency", want))
			},
			Entry("shared for a virtual channel", true, control.ConcurrencyShared),
			Entry(
				"exclusive for a stored channel",
				false,
				control.ConcurrencyExclusive,
			),
		)
		It("Should hold neither an expression nor operations", func() {
			ch := channel.Channel{Handle: "payload", DataType: telem.Float64T}
			Expect(ch.ToPayload()).ToNot(HaveKey("expression"))
			Expect(ch.ToPayload()).ToNot(HaveKey("operations"))
		})
	})
	Describe("Search", func() {
		It(
			"Should return the channels whose name matches the term",
			func(ctx SpecContext) {
				inlet := channel.Channel{
					Handle:   "turbopump_inlet_pressure",
					DataType: telem.Int64T,
					Virtual:  true,
				}
				outlet := channel.Channel{
					Handle:   "turbopump_outlet_pressure",
					DataType: telem.Int64T,
					Virtual:  true,
				}
				Create(ctx, db, svc, &inlet)
				Create(ctx, db, svc, &outlet)
				q := search.Query[resource.ID]{Term: "turbopump inlet", Limit: 10}
				Expect(
					MustSucceed(svc.Resources().Search(ctx, db, q)).Keys,
				).To(Equal([]resource.ID{inlet.ResourceID()}))
				q = search.Query[resource.ID]{Term: "turbopump", Limit: 10}
				Expect(MustSucceed(svc.Resources().Search(ctx, db, q)).Keys).
					To(ConsistOf(inlet.ResourceID(), outlet.ResourceID()))
			},
		)
	})
})
