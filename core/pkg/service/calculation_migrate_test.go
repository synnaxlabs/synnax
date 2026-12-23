// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apicalculation "github.com/synnaxlabs/synnax/pkg/api/calculation"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Calculation grants upgrade", func() {
	It("Should grant calculations to a custom policy that grants channels", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		keys := MustSucceed(n.Channel.Allocate(ctx, []distchannel.Channel{
			{Name: "doubled", Leaseholder: node.KeyFree, Virtual: true},
		}))
		doubled := channelv1.Channel{
			Name:        keys[0].Name,
			Leaseholder: node.KeyFree,
			LocalKey:    keys[0].LocalKey,
			DataType:    telem.Float32T,
			Virtual:     true,
			Expression:  "return 2",
		}
		channels := gorp.WrapWriter[channelv1.Key, *channelv1.Channel](n.DB)
		Expect(channels.Set(ctx, &doubled)).To(Succeed())
		// v0.62 stores role and policy records, and their chains have run.
		roles := MustSucceed(role.OpenService(ctx, role.ServiceConfig{DB: n.DB}))
		policies := MustSucceed(policy.OpenService(ctx, policy.ServiceConfig{
			DB:   n.DB,
			Role: roles,
		}))
		r := role.Role{Name: "Channels only"}
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return roles.NewWriter(tx, false).Create(ctx, &r)
		})).To(Succeed())
		Expect(policies.Close()).To(Succeed())
		Expect(roles.Close()).To(Succeed())
		byType := policy.Policy{
			Key:     uuid.New(),
			Name:    "every channel",
			Objects: []resource.ID{{Type: resource.TypeChannel}},
			Actions: []access.Action{access.ActionRetrieve},
			Role:    r.Key,
		}
		byKey := policy.Policy{
			Key:     uuid.New(),
			Name:    "doubled",
			Objects: []resource.ID{channel.ResourceID(doubled.Key())},
			Actions: []access.Action{access.ActionUpdate},
			Role:    r.Key,
		}
		stored := gorp.WrapWriter[policy.Key, *policy.Policy](n.DB)
		Expect(stored.Set(ctx, &byType, &byKey)).To(Succeed())

		l := MustOpenContext(layer.Open(ctx, n))

		objectsOf := func(key policy.Key) []resource.ID {
			GinkgoHelper()
			var p policy.Policy
			Expect(l.RBAC.Policy.NewRetrieve().
				Where(policy.MatchKeys(key)).
				Entry(&p).
				Exec(ctx, n.DB)).To(Succeed())
			return p.Objects
		}
		Expect(objectsOf(byType.Key)).To(ConsistOf(
			resource.ID{Type: resource.TypeChannel},
			resource.ID{Type: resource.TypeCalculation},
		))
		Expect(objectsOf(byKey.Key)).To(ConsistOf(
			channel.ResourceID(doubled.Key()),
			calculation.ResourceID(
				calculationOf(ctx, n, l.Calculation, doubled.Key()).Key,
			),
		))
	})
})

var _ = Describe("Calculated channels of a channel-only subject after upgrade", func() {
	It("Should let the subject create and edit through the calculation API and "+
		"retrieve through both APIs", func(
		ctx SpecContext,
	) {
		n := testutil.NewNode(ctx)
		keys := MustSucceed(n.Channel.Allocate(ctx, []distchannel.Channel{
			{Name: "doubled", Leaseholder: node.KeyFree, Virtual: true},
		}))
		doubled := channelv1.Channel{
			Name:        keys[0].Name,
			Leaseholder: node.KeyFree,
			LocalKey:    keys[0].LocalKey,
			DataType:    telem.Float32T,
			Virtual:     true,
			Expression:  "return 2",
		}
		channels := gorp.WrapWriter[channelv1.Key, *channelv1.Channel](n.DB)
		Expect(channels.Set(ctx, &doubled)).To(Succeed())
		roles := MustSucceed(role.OpenService(ctx, role.ServiceConfig{DB: n.DB}))
		policies := MustSucceed(policy.OpenService(ctx, policy.ServiceConfig{
			DB:   n.DB,
			Role: roles,
		}))
		r := role.Role{Name: "Channel editors"}
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return roles.NewWriter(tx, false).Create(ctx, &r)
		})).To(Succeed())
		Expect(policies.Close()).To(Succeed())
		Expect(roles.Close()).To(Succeed())
		stored := gorp.WrapWriter[policy.Key, *policy.Policy](n.DB)
		Expect(stored.Set(ctx, &policy.Policy{
			Key:     uuid.New(),
			Name:    "every channel",
			Objects: []resource.ID{{Type: resource.TypeChannel}},
			Actions: []access.Action{
				access.ActionCreate,
				access.ActionRetrieve,
				access.ActionUpdate,
			},
			Role: r.Key,
		})).To(Succeed())

		l := MustOpenContext(layer.Open(ctx, n))

		var u user.User
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) (err error) {
			u, err = l.User.NewWriter(tx).Create(ctx, user.User{
				Name: "editor-" + uuid.New().String(),
				Role: r.Key,
			})
			return err
		})).To(Succeed())
		apiChannels := MustSucceed(apichannel.NewService(apichannel.ServiceConfig{
			DB:          n.DB,
			RBAC:        l.RBAC,
			Channel:     l.Channel,
			Calculation: l.Calculation,
			Holders:     l.TaskHolders,
			Impact:      l.Impact,
			Tree:        l.Tree,
		}))
		apiCalculations := MustSucceed(apicalculation.NewService(
			apicalculation.ServiceConfig{
				Calculation: l.Calculation,
				Status:      l.Status,
				RBAC:        l.RBAC,
			},
		))
		binder := MustSucceed(bind.NewService(bind.ServiceConfig{
			DB:                n.DB,
			RBAC:              l.RBAC,
			Held:              apiauth.HeldTables(),
			Holders:           l.TaskHolders,
			IdempotencySecret: []byte("secret"),
		}))
		authed := AuthedCtx(ctx, u)

		created := MustSucceed(bind.WriteRetrievable(binder, apiCalculations.Create)(
			authed,
			apicalculation.CreateRequest{Calculations: []apicalculation.Input{{
				Calculation: calculation.Calculation{Expression: "return 3"},
				Name:        "tripled",
			}}},
		)).Calculations[0]
		listed := MustSucceed(bind.Read(binder, apiChannels.Retrieve)(
			authed,
			apichannel.RetrieveRequest{Where: &channel.Where{
				Key: &filter.Set[channel.Key]{
					In: channel.Keys{doubled.Key(), created.Output},
				},
			}},
		)).Channels
		Expect(listed).To(ConsistOf(
			SatisfyAll(
				HaveField("Key", doubled.Key()),
				HaveField("Calculation", HaveValue(Equal(
					calculationOf(ctx, n, l.Calculation, doubled.Key()).Key,
				))),
			),
			SatisfyAll(
				HaveField("Key", created.Output),
				HaveField("Calculation", HaveValue(Equal(created.Key))),
			),
		))
		retrieved := MustSucceed(bind.Read(binder, apiCalculations.Retrieve)(
			authed,
			apicalculation.RetrieveRequest{},
		)).Calculations
		outputs := make([]channel.Key, len(retrieved))
		for i, c := range retrieved {
			outputs[i] = c.Output
		}
		Expect(outputs).To(ContainElements(doubled.Key(), created.Output))

		Expect(bind.Write(binder, apiChannels.Dispatch)(
			authed,
			apichannel.DispatchRequest{
				Key: doubled.Key(),
				Actions: []channel.Action{channel.NewSetAction(channel.SetPayload{
					Path:  []string{"expression"},
					Value: "return 4",
				})},
			},
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("expression")),
		))
		Expect(calculationOf(ctx, n, l.Calculation, doubled.Key()).Expression).
			To(Equal("return 2"))
		set := calculation.NewSetExpressionAction(calculation.SetExpressionPayload{
			Expression: "return 5",
		})
		Expect(bind.WriteRetrievable(binder, apiCalculations.Dispatch)(
			authed,
			apicalculation.DispatchRequest{
				Key:     calculationOf(ctx, n, l.Calculation, doubled.Key()).Key,
				Actions: []calculation.Action{set},
			},
		)).Error().To(Succeed())
		Expect(calculationOf(ctx, n, l.Calculation, doubled.Key()).Expression).
			To(Equal("return 5"))
	})
})

// calculationOf returns the calculation that writes the channel with key output.
func calculationOf(
	ctx context.Context,
	n testutil.Node,
	calculations *calculation.Service,
	output channel.Key,
) calculation.Calculation {
	GinkgoHelper()
	var c calculation.Calculation
	Expect(calculations.NewRetrieve().
		Where(calculation.MatchOutputs(output)).
		Entry(&c).
		Exec(ctx, n.DB)).To(Succeed())
	return c
}

// openUpgraded runs create on a node, then returns a node over the same storage with no
// first-open records of the key counters, as a v0.62 Core left it. Each key that create
// allocates then counts as issued at the first open.
func openUpgraded(ctx context.Context, create func(n testutil.Node)) testutil.Node {
	GinkgoHelper()
	store := DeferClose(storagetestutil.OpenLayer(GinkgoT().Context()))
	first := testutil.OpenNode(ctx, distribution.LayerConfig{Storage: store.Layer})
	create(first)
	host := first.Identity.HostKey.String()
	Expect(first.Close()).To(Succeed())
	for _, counter := range []string{"leasedCounter", "counter.free"} {
		record := host + ".distribution.channel." + counter + ".firstOpen"
		Expect(store.KV.Delete(ctx, []byte(record))).To(Succeed())
	}
	return testutil.NewNode(ctx, distribution.LayerConfig{Storage: store.Layer})
}

var _ = Describe("Calculation records upgrade", func() {
	It("Should build a record for each calculated channel of a v0.62 store", func(
		ctx SpecContext,
	) {
		var plain, doubled, windowed channelv1.Channel
		n := openUpgraded(ctx, func(n testutil.Node) {
			createV062Store(ctx, n, &plain, &doubled, &windowed)
		})
		l := MustOpenContext(layer.Open(ctx, n))

		var records []calculation.Calculation
		Expect(l.Calculation.NewRetrieve().Entries(&records).Exec(ctx, n.DB)).
			To(Succeed())
		byOutput := make(map[channel.Key]calculation.Calculation, len(records))
		for _, c := range records {
			byOutput[c.Output] = c
		}
		Expect(byOutput).To(HaveKey(doubled.Key()))
		Expect(byOutput).To(HaveKey(windowed.Key()))
		Expect(byOutput).ToNot(HaveKey(plain.Key()))
		Expect(byOutput[doubled.Key()].Expression).To(Equal("return plain * 2"))
		Expect(byOutput[doubled.Key()].Reads).To(Equal([]channel.Key{plain.Key()}))
		Expect(byOutput[doubled.Key()].Operations).To(BeEmpty())
		Expect(byOutput[windowed.Key()].Operations).To(Equal([]calculation.Operation{
			{Variant: calculation.AvgOperation{
				Window: calculation.Window{Duration: new(telem.Second)},
			}},
			{Variant: calculation.MaxOperation{
				Window: calculation.Window{Reset: new(plain.Key())},
			}},
		}))
		Expect(gorp.NewRetrieve[status.Key, *status.Status[any]]().
			Where(gorp.MatchKeys[status.Key, *status.Status[any]](v062StatusKey)).
			Exists(ctx, n.DB)).To(BeFalse())
	})

	It("Should give a calculated channel the same calculation key on each store", func(
		ctx SpecContext,
	) {
		keyOn := func() (channel.Key, calculation.Key) {
			GinkgoHelper()
			var plain, doubled, windowed channelv1.Channel
			n := openUpgraded(ctx, func(n testutil.Node) {
				createV062Store(ctx, n, &plain, &doubled, &windowed)
			})
			l := MustOpenContext(layer.Open(ctx, n))
			c := calculationOf(ctx, n, l.Calculation, doubled.Key())
			return doubled.Key(), c.Key
		}
		firstOutput, first := keyOn()
		secondOutput, second := keyOn()
		Expect(secondOutput).To(Equal(firstOutput))
		Expect(second).To(Equal(first))
	})

	It("Should keep no duration for a stored duration of 0 or less", func(
		ctx SpecContext,
	) {
		var windowed channelv1.Channel
		n := openUpgraded(ctx, func(n testutil.Node) {
			keys := MustSucceed(n.Channel.Allocate(ctx, []distchannel.Channel{
				{Name: "windowed", Leaseholder: node.KeyFree, Virtual: true},
			}))
			windowed = channelv1.Channel{
				Name:        keys[0].Name,
				Leaseholder: node.KeyFree,
				LocalKey:    keys[0].LocalKey,
				DataType:    telem.Float32T,
				Virtual:     true,
				Expression:  "return 3",
				Operations: []channelv1.Operation{
					{Type: channelv1.OperationTypeMin},
					{Type: channelv1.OperationTypeMax, Duration: -telem.Second},
					{Type: channelv1.OperationTypeAvg, Duration: telem.Second},
				},
			}
			Expect(gorp.WrapWriter[channelv1.Key, *channelv1.Channel](n.DB).
				Set(ctx, &windowed)).To(Succeed())
		})
		l := MustOpenContext(layer.Open(ctx, n))
		c := calculationOf(ctx, n, l.Calculation, windowed.Key())
		Expect(c.Operations).To(Equal([]calculation.Operation{
			{Variant: calculation.MinOperation{}},
			{Variant: calculation.MaxOperation{}},
			{Variant: calculation.AvgOperation{
				Window: calculation.Window{Duration: new(telem.Second)},
			}},
		}))
	})

	It("Should keep a warning for an operation it drops for no type", func(
		ctx SpecContext,
	) {
		var untyped channelv1.Channel
		n := openUpgraded(ctx, func(n testutil.Node) {
			keys := MustSucceed(n.Channel.Allocate(ctx, []distchannel.Channel{
				{Name: "untyped", Leaseholder: node.KeyFree, Virtual: true},
			}))
			untyped = channelv1.Channel{
				Name:        keys[0].Name,
				Leaseholder: node.KeyFree,
				LocalKey:    keys[0].LocalKey,
				DataType:    telem.Float32T,
				Virtual:     true,
				Expression:  "return 3",
				Operations: []channelv1.Operation{
					{Duration: telem.Second},
					{Type: channelv1.OperationTypeMax},
				},
			}
			Expect(gorp.WrapWriter[channelv1.Key, *channelv1.Channel](n.DB).
				Set(ctx, &untyped)).To(Succeed())
		})

		l := MustOpenContext(layer.Open(ctx, n))

		c := calculationOf(ctx, n, l.Calculation, untyped.Key())
		Expect(c.Operations).To(Equal([]calculation.Operation{
			{Variant: calculation.MaxOperation{}},
		}))
		var statuses []status.Status[any]
		Expect(l.Status.NewRetrieve[any]().Entries(&statuses).Exec(ctx, n.DB)).
			To(Succeed())
		warnings := lo.Filter(statuses, func(s status.Status[any], _ int) bool {
			return s.Message == "Dropped operations with no type"
		})
		Expect(warnings).To(HaveLen(1))
		warning := warnings[0]
		Expect(warning.Owner).To(BeNil())
		Expect(warning.Variant).To(Equal(status.VariantWarning))
		Expect(warning.Name).To(Equal("untyped"))
		Expect(warning.Description).To(Equal(
			"The upgrade dropped the stored operations of untyped that had no type. " +
				"Add them again to keep them.",
		))
	})

	Describe("Indexes", func() {
		It("Should give a calculated channel with no index none", func(
			ctx SpecContext,
		) {
			var plain, doubled, windowed channelv1.Channel
			n := openUpgraded(ctx, func(n testutil.Node) {
				createV062Store(ctx, n, &plain, &doubled, &windowed)
			})
			l := MustOpenContext(layer.Open(ctx, n))
			output := storedChannel(ctx, n, l.Channel, doubled.Key())
			Expect(output.Index()).To(BeZero())
			Expect(output.DataType).To(Equal(telem.Float32T))
			Expect(calculationOf(ctx, n, l.Calculation, doubled.Key()).Expression).
				To(Equal("return plain * 2"))
			Expect(MustSucceed(l.Channel.NewRetrieve().
				Where(channel.MatchNames("doubled_time")).
				Exists(ctx, n.DB))).To(BeFalse())
		})

		It("Should delete the time channel that a v0.62 Core gave a calculated "+
			"channel", func(ctx SpecContext) {
			var plain, doubled, windowed, index channelv1.Channel
			n := openUpgraded(ctx, func(n testutil.Node) {
				createV062Store(ctx, n, &plain, &doubled, &windowed)
				index = createV062Channel(ctx, n, channelv1.Channel{
					Name:     "doubled_time",
					DataType: telem.TimestampT,
					IsIndex:  true,
				})
				doubled.LocalIndex = index.LocalKey
				Expect(gorp.WrapWriter[channelv1.Key, *channelv1.Channel](n.DB).
					Set(ctx, &doubled)).To(Succeed())
			})
			l := MustOpenContext(layer.Open(ctx, n))
			output := storedChannel(ctx, n, l.Channel, doubled.Key())
			Expect(output.Index()).To(BeZero())
			Expect(output.DataType).To(Equal(telem.Float32T))
			Expect(calculationOf(ctx, n, l.Calculation, doubled.Key()).Expression).
				To(Equal("return plain * 2"))
			Expect(MustSucceed(l.Channel.NewRetrieve().
				Where(channel.MatchKeys(index.Key())).
				Exists(ctx, n.DB))).To(BeFalse())
		})

		It("Should not give a calculated channel the free index of its name", func(
			ctx SpecContext,
		) {
			var plain, doubled, windowed, orphan channelv1.Channel
			n := openUpgraded(ctx, func(n testutil.Node) {
				createV062Store(ctx, n, &plain, &doubled, &windowed)
				orphan = createV062Channel(ctx, n, channelv1.Channel{
					Name:     "doubled_time",
					DataType: telem.TimestampT,
					IsIndex:  true,
				})
			})
			l := MustOpenContext(layer.Open(ctx, n))
			Expect(storedChannel(ctx, n, l.Channel, doubled.Key()).Index()).
				To(BeZero())
			kept := storedChannel(ctx, n, l.Channel, orphan.Key())
			Expect(kept.Name).To(Equal("doubled_time"))
			Expect(kept.IsIndex).To(BeTrue())
		})

		It("Should keep no index when a channel that is not an index holds its name",
			func(ctx SpecContext) {
				var plain, doubled, windowed, holder channelv1.Channel
				n := openUpgraded(ctx, func(n testutil.Node) {
					createV062Store(ctx, n, &plain, &doubled, &windowed)
					holder = createV062Channel(ctx, n, channelv1.Channel{
						Name:     "doubled_time",
						DataType: telem.Float32T,
					})
				})
				l := MustOpenContext(layer.Open(ctx, n))
				Expect(storedChannel(ctx, n, l.Channel, doubled.Key()).LocalIndex).
					To(BeZero())
				Expect(storedChannel(ctx, n, l.Channel, holder.Key()).IsIndex).
					To(BeFalse())
				Expect(storedChannel(ctx, n, l.Channel, windowed.Key()).LocalIndex).
					To(BeZero())
			},
		)

		It("Should keep no index for a calculated channel with no data type", func(
			ctx SpecContext,
		) {
			var untyped channelv1.Channel
			n := openUpgraded(ctx, func(n testutil.Node) {
				untyped = createV062Channel(ctx, n, channelv1.Channel{
					Name:       "untyped",
					Expression: "return 1",
				})
			})
			l := MustOpenContext(layer.Open(ctx, n))
			Expect(storedChannel(ctx, n, l.Channel, untyped.Key()).LocalIndex).
				To(BeZero())
			Expect(l.Channel.NewRetrieve().
				Where(channel.MatchNames("untyped_time")).
				Exists(ctx, n.DB)).To(BeFalse())
		})
	})
})

var _ = Describe("Calculation primaries upgrade", func() {
	It("Should name no primary in a calculation that the upgrade builds", func(
		ctx SpecContext,
	) {
		var plain, doubled, windowed channelv1.Channel
		n := openUpgraded(ctx, func(n testutil.Node) {
			createV062Store(ctx, n, &plain, &doubled, &windowed)
		})
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(calculationOf(ctx, n, l.Calculation, doubled.Key()).Primary).
			To(BeNil())
		Expect(calculationOf(ctx, n, l.Calculation, windowed.Key()).Primary).
			To(BeNil())
	})

	It("Should name no primary in a calculation whose expression does not analyze, "+
		"nor at its next save", func(ctx SpecContext) {
		var plain, doubled, windowed, broken channelv1.Channel
		n := openUpgraded(ctx, func(n testutil.Node) {
			createV062Store(ctx, n, &plain, &doubled, &windowed)
			broken = createV062Channel(ctx, n, channelv1.Channel{
				Name:       "broken",
				DataType:   telem.Float32T,
				Expression: "return missing + plain",
			})
		})
		l := MustOpenContext(layer.Open(ctx, n))
		c := calculationOf(ctx, n, l.Calculation, broken.Key())
		Expect(c.Primary).To(BeNil())
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := l.Calculation.NewWriter(tx).Apply(
				ctx,
				c.Key,
				calculation.NewSetExpressionAction(calculation.SetExpressionPayload{
					Expression: "return plain * 3",
				}),
			)
			return err
		})).To(Succeed())
		c = calculationOf(ctx, n, l.Calculation, broken.Key())
		Expect(c.Expression).To(Equal("return plain * 3"))
		Expect(c.Primary).To(BeNil())
	})

	It("Should delete the time channel of a calculation when an input fails to "+
		"read", func(ctx SpecContext) {
		var plain, doubled, windowed, ghost, reader, readerTime channelv1.Channel
		n := openUpgraded(ctx, func(n testutil.Node) {
			createV062Store(ctx, n, &plain, &doubled, &windowed)
			// The records of ghost and its index have no storage channels, so a read of
			// the index fails.
			keys := MustSucceed(n.Channel.Allocate(ctx, []distchannel.Channel{
				{Name: "ghost_time", IsIndex: true},
				{Name: "ghost"},
			}))
			index := channelv1.Channel{
				Name:        "ghost_time",
				Leaseholder: keys[0].Leaseholder,
				LocalKey:    keys[0].LocalKey,
				LocalIndex:  keys[0].LocalKey,
				IsIndex:     true,
				DataType:    telem.TimestampT,
			}
			ghost = channelv1.Channel{
				Name:        "ghost",
				Leaseholder: keys[1].Leaseholder,
				LocalKey:    keys[1].LocalKey,
				LocalIndex:  keys[0].LocalKey,
				DataType:    telem.Float32T,
			}
			Expect(gorp.WrapWriter[channelv1.Key, *channelv1.Channel](n.DB).
				Set(ctx, &index, &ghost)).To(Succeed())
			reader = createV062Channel(ctx, n, channelv1.Channel{
				Name:       "reader",
				DataType:   telem.Float32T,
				Expression: "return plain + ghost",
			})
			readerTime = createV062Channel(ctx, n, channelv1.Channel{
				Name:     "reader_time",
				DataType: telem.TimestampT,
				IsIndex:  true,
			})
			reader.LocalIndex = readerTime.LocalKey
			Expect(gorp.WrapWriter[channelv1.Key, *channelv1.Channel](n.DB).
				Set(ctx, &reader)).To(Succeed())
		})
		l := MustOpenContext(layer.Open(ctx, n))
		Expect(calculationOf(ctx, n, l.Calculation, reader.Key()).Primary).
			To(BeNil())
		Expect(storedChannel(ctx, n, l.Channel, reader.Key()).Index()).To(BeZero())
		Expect(MustSucceed(l.Channel.NewRetrieve().
			Where(channel.MatchKeys(readerTime.Key())).
			Exists(ctx, n.DB))).To(BeFalse())
	})
})

// storedChannel returns the stored channel with key.
func storedChannel(
	ctx context.Context,
	n testutil.Node,
	channels *channel.Service,
	key channel.Key,
) channel.Channel {
	GinkgoHelper()
	var ch channel.Channel
	Expect(channels.NewRetrieve().
		Where(channel.MatchKeys(key)).
		Entry(&ch).
		Exec(ctx, n.DB)).To(Succeed())
	return ch
}

// createV062Channel writes ch as the free virtual channel record that v0.62 stores,
// under a key that its counter issued, and returns the record.
func createV062Channel(
	ctx context.Context,
	n testutil.Node,
	ch channelv1.Channel,
) channelv1.Channel {
	GinkgoHelper()
	keys := MustSucceed(n.Channel.Allocate(ctx, []distchannel.Channel{{
		Name:        ch.Name,
		Leaseholder: node.KeyFree,
		Virtual:     true,
		IsIndex:     ch.IsIndex,
	}}))
	ch.Leaseholder = node.KeyFree
	ch.Virtual = true
	ch.LocalKey = keys[0].LocalKey
	ch.LocalIndex = keys[0].LocalIndex
	Expect(gorp.WrapWriter[channelv1.Key, *channelv1.Channel](n.DB).Set(ctx, &ch)).
		To(Succeed())
	return ch
}

// v062StatusKey is the key of the status that createV062Store gives the doubled
// channel.
const v062StatusKey = "calculation-status"

// createV062Store writes the channel and status records that v0.62 stores for a plain
// channel, a calculated channel with a status, and a calculated channel with
// operations.
func createV062Store(
	ctx context.Context,
	n testutil.Node,
	plain, doubled, windowed *channelv1.Channel,
) {
	GinkgoHelper()
	// v0.62 stores channel v1 records, under keys that its counter issued.
	keys := MustSucceed(n.Channel.Allocate(ctx, []distchannel.Channel{
		{Name: "plain", Leaseholder: node.KeyFree, Virtual: true},
		{Name: "doubled", Leaseholder: node.KeyFree, Virtual: true},
		{Name: "windowed", Leaseholder: node.KeyFree, Virtual: true},
	}))
	virtual := func(i int) channelv1.Channel {
		return channelv1.Channel{
			Name:        keys[i].Name,
			Leaseholder: node.KeyFree,
			LocalKey:    keys[i].LocalKey,
			DataType:    telem.Float32T,
			Virtual:     true,
		}
	}
	*plain = virtual(0)
	*doubled = virtual(1)
	doubled.Expression = "return plain * 2"
	*windowed = virtual(2)
	windowed.Expression = "return 3"
	windowed.Operations = []channelv1.Operation{
		{Type: channelv1.OperationTypeAvg, Duration: telem.Second},
		{Type: channelv1.OperationTypeMax, ResetChannel: plain.Key()},
	}
	Expect(gorp.WrapWriter[channelv1.Key, *channelv1.Channel](n.DB).
		Set(ctx, plain, doubled, windowed)).To(Succeed())
	// v0.62 stores status v2 records, and its status chain has run, so opening the
	// status service once applies the chain before the record is written.
	Expect(MustSucceed(status.OpenService(ctx, status.ServiceConfig{DB: n.DB})).
		Close()).To(Succeed())
	owned := status.Status[any]{
		Key:     v062StatusKey,
		Name:    doubled.Name,
		Variant: status.VariantError,
		Message: "Failed to compile calculation",
		Owner:   new(channel.ResourceID(doubled.Key())),
	}
	Expect(gorp.WrapWriter[status.Key, *status.Status[any]](n.DB).Set(ctx, &owned)).
		To(Succeed())
}
