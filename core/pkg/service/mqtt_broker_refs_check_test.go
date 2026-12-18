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
	"strconv"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// brokerTable is the table of the brokers. A heal finds it by its resource type.
const brokerTable = string(resource.TypeMqttBroker)

// brokerBinding is one channel field of a broker.
type brokerBinding struct {
	// index is true when the field holds an index channel.
	index bool
	// set binds the field to k, and each other channel of its binding to a spare.
	set func(b *broker.Broker, k channel.Key)
	// ref is the name of the reference that holds the field.
	ref string
	// dir is the direction of the use that the field lists.
	dir channel.Direction
}

func newBroker(rk rack.Key) broker.Broker {
	var b broker.Broker
	b.SetDefaults()
	b.Key, b.Rack, b.Name = uuid.New(), rk, "Plant broker"
	b.Address = net.Address{Host: "localhost"}
	return b
}

func plainRead(index, ch channel.Key) broker.Read {
	return broker.Read{Variant: broker.PlainRead{
		Topic:   "plant/tc",
		Message: uuid.New(),
		Index:   index,
		Channel: ch,
	}}
}

func sparkplugRead(index, ch channel.Key) broker.Read {
	return broker.Read{Variant: broker.SparkplugRead{
		Group:    "plant",
		EdgeNode: "edge",
		Tag:      "tc",
		Index:    index,
		Channel:  ch,
	}}
}

func plainWrite(ch channel.Key) broker.Write {
	return broker.Write{Variant: broker.PlainWrite{
		Topic:   "plant/valve",
		Field:   uuid.New(),
		Channel: ch,
	}}
}

// expectRestricted fails the spec unless err is the refusal of a delete that the
// broker with key b holds through the reference named ref.
func expectRestricted(err error, b broker.Key, ref string) {
	GinkgoHelper()
	re, ok := errors.AsType[gorp.RestrictError](err)
	Expect(ok).To(BeTrue(), "%v", err)
	Expect(re.Holder).To(Equal(gorp.NewTarget(brokerTable, b)))
	Expect(re.Reference).To(Equal(ref))
}

var _ = Describe(
	"Check: the channel references of MQTT brokers",
	Ordered,
	ContinueOnFailure,
	func() {
		var (
			n         testutil.Node
			l         *service.Layer
			rk        rack.Rack
			spareIdx  channel.Key
			spareData channel.Key
		)
		newChannel := func(ctx SpecContext, index bool) channel.Key {
			GinkgoHelper()
			c := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			if index {
				c = channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.TimestampT,
					IsIndex:  true,
				}
			}
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return l.Channel.NewWriter(tx).Create(ctx, &c)
			})).To(Succeed())
			return c.Key()
		}
		deleteChannel := func(ctx SpecContext, k channel.Key) error {
			return n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return l.Channel.NewWriter(tx).Delete(ctx, k, false)
			})
		}
		create := func(ctx SpecContext, b broker.Broker) error {
			return n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return l.MQTT.Brokers.NewWriter(tx).Create(ctx, &b)
			})
		}
		setList := func(
			ctx SpecContext,
			key broker.Key,
			path string,
			value any,
		) error {
			return n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return l.MQTT.Brokers.NewWriter(tx).Apply(
					ctx,
					key,
					broker.NewSetAction(broker.SetPayload{
						Path:  []string{path},
						Value: value,
					}),
				)
			})
		}
		stored := func(ctx SpecContext, key broker.Key) (broker.Broker, error) {
			var b broker.Broker
			err := l.MQTT.Brokers.NewRetrieve().
				Where(broker.MatchKeys(key)).
				Entry(&b).
				Exec(ctx, n.DB)
			return b, err
		}
		usesOf := func(ctx SpecContext, k channel.Key) []channel.Use {
			GinkgoHelper()
			uses := MustSucceed(l.Channel.Uses(ctx, n.DB, []channel.Key{k}))
			Expect(uses).To(HaveLen(1))
			return uses[0]
		}

		BeforeAll(func(ctx SpecContext) {
			ShouldNotLeakGoroutines()
			n = testutil.NewNode(ctx)
			l = MustOpenContext(layer.Open(ctx, n))
			rk = rack.Rack{
				Name:         "Plant rack",
				Integrations: []rack.Integration{broker.Integration},
			}
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return l.Rack.NewWriter(tx).Create(ctx, &rk)
			})).To(Succeed())
			spareIdx = newChannel(ctx, true)
			spareData = newChannel(ctx, false)
		})

		bindings := []TableEntry{
			Entry("the index of a plain read", brokerBinding{
				index: true,
				set: func(b *broker.Broker, k channel.Key) {
					b.Reads = []broker.Read{plainRead(k, spareData)}
				},
				ref: "reads.index",
				dir: channel.DirectionWrite,
			}),
			Entry("the channel of a plain read", brokerBinding{
				set: func(b *broker.Broker, k channel.Key) {
					b.Reads = []broker.Read{plainRead(spareIdx, k)}
				},
				ref: "reads.channel",
				dir: channel.DirectionWrite,
			}),
			Entry("the index of a Sparkplug read", brokerBinding{
				index: true,
				set: func(b *broker.Broker, k channel.Key) {
					b.Reads = []broker.Read{sparkplugRead(k, spareData)}
				},
				ref: "reads.index",
				dir: channel.DirectionWrite,
			}),
			Entry("the channel of a Sparkplug read", brokerBinding{
				set: func(b *broker.Broker, k channel.Key) {
					b.Reads = []broker.Read{sparkplugRead(spareIdx, k)}
				},
				ref: "reads.channel",
				dir: channel.DirectionWrite,
			}),
			Entry("the channel of a plain write", brokerBinding{
				set: func(b *broker.Broker, k channel.Key) {
					b.Writes = []broker.Write{plainWrite(k)}
				},
				ref: "writes.channel",
				dir: channel.DirectionRead,
			}),
			Entry("the channel of a Sparkplug write", brokerBinding{
				set: func(b *broker.Broker, k channel.Key) {
					b.Writes = []broker.Write{{Variant: broker.SparkplugWrite{
						Group:    "plant",
						EdgeNode: "edge",
						Tag:      "valve",
						Channel:  k,
					}}}
				},
				ref: "writes.channel",
				dir: channel.DirectionRead,
			}),
			Entry("the channel of an edge command", brokerBinding{
				set: func(b *broker.Broker, k channel.Key) {
					b.EdgeCommands = []broker.EdgeCommand{{
						Group:    "plant",
						EdgeNode: "core",
						Tag:      "rebirth",
						Channel:  k,
					}}
				},
				ref: "edge_commands.channel",
				dir: channel.DirectionWrite,
			}),
		}

		DescribeTable(
			"Should refuse the delete of a channel that a broker binds, name the "+
				"broker, and list the broker in the uses of the channel",
			func(ctx SpecContext, bb brokerBinding) {
				k := newChannel(ctx, bb.index)
				b := newBroker(rk.Key)
				bb.set(&b, k)
				Expect(create(ctx, b)).To(Succeed())
				expectRestricted(deleteChannel(ctx, k), b.Key, bb.ref)
				Expect(usesOf(ctx, k)).To(Equal([]channel.Use{{
					Holder:    gorp.NewTarget(brokerTable, b.Key),
					Direction: bb.dir,
				}}))
			},
			bindings,
		)

		DescribeTable(
			"Should link a broker to each channel that it binds as a use, never as a "+
				"place",
			func(ctx SpecContext, bb brokerBinding) {
				k := newChannel(ctx, bb.index)
				b := newBroker(rk.Key)
				bb.set(&b, k)
				Expect(create(ctx, b)).To(Succeed())
				target := gorp.NewTarget(string(resource.TypeChannel), k)
				var kinds []gorp.LinkKind
				Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
					links, err := gorp.LinksOf(
						ctx,
						tx,
						gorp.NewTarget(brokerTable, b.Key),
					)
					for _, link := range links {
						if link.Target == target {
							kinds = append(kinds, link.Kind)
						}
					}
					return err
				})).To(Succeed())
				Expect(kinds).To(Equal([]gorp.LinkKind{gorp.Use}))
			},
			bindings,
		)

		DescribeTable(
			"Should refuse a broker that binds a deleted channel, and store nothing",
			func(ctx SpecContext, bb brokerBinding) {
				k := newChannel(ctx, bb.index)
				Expect(deleteChannel(ctx, k)).To(Succeed())
				b := newBroker(rk.Key)
				bb.set(&b, k)
				Expect(create(ctx, b)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"channel "+strconv.FormatUint(uint64(k), 10)+" does not exist",
					)),
				))
				Expect(stored(ctx, b.Key)).Error().To(MatchError(query.ErrNotFound))
			},
			bindings,
		)

		DescribeTable(
			"Should refuse an edit that binds a deleted channel, and keep the stored "+
				"bindings",
			func(ctx SpecContext, bb brokerBinding) {
				k := newChannel(ctx, bb.index)
				Expect(deleteChannel(ctx, k)).To(Succeed())
				b := newBroker(rk.Key)
				Expect(create(ctx, b)).To(Succeed())
				edited := b
				bb.set(&edited, k)
				var acts []broker.Action
				set := func(path string, value any) {
					acts = append(acts, broker.NewSetAction(
						broker.SetPayload{Path: []string{path}, Value: value},
					))
				}
				if len(edited.Reads) > 0 {
					set("reads", edited.Reads)
				}
				if len(edited.Writes) > 0 {
					set("writes", edited.Writes)
				}
				if len(edited.EdgeCommands) > 0 {
					set("edge_commands", edited.EdgeCommands)
				}
				Expect(acts).To(HaveLen(1))
				Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
					return l.MQTT.Brokers.NewWriter(tx).Apply(ctx, b.Key, acts...)
				})).To(MatchError(validate.ErrValidation))
				got := MustSucceed(stored(ctx, b.Key))
				Expect(got.Reads).To(BeEmpty())
				Expect(got.Writes).To(BeEmpty())
				Expect(got.EdgeCommands).To(BeEmpty())
			},
			bindings,
		)

		It("Should list one use for each direction of a channel that a broker reads "+
			"and writes", func(ctx SpecContext) {
			k := newChannel(ctx, false)
			b := newBroker(rk.Key)
			b.Reads = []broker.Read{plainRead(spareIdx, k)}
			b.Writes = []broker.Write{plainWrite(k)}
			Expect(create(ctx, b)).To(Succeed())
			holder := gorp.NewTarget(brokerTable, b.Key)
			Expect(usesOf(ctx, k)).To(ConsistOf(
				channel.Use{Holder: holder, Direction: channel.DirectionRead},
				channel.Use{Holder: holder, Direction: channel.DirectionWrite},
			))
		})

		It(
			"Should free the channel that an edit unbinds, and refuse the delete of "+
				"the channel that it binds instead",
			func(ctx SpecContext) {
				before, after := newChannel(ctx, false), newChannel(ctx, false)
				b := newBroker(rk.Key)
				b.Writes = []broker.Write{plainWrite(before)}
				Expect(create(ctx, b)).To(Succeed())
				Expect(setList(
					ctx,
					b.Key,
					"writes",
					[]broker.Write{plainWrite(after)},
				)).To(Succeed())
				Expect(usesOf(ctx, before)).To(BeEmpty())
				Expect(deleteChannel(ctx, before)).To(Succeed())
				expectRestricted(deleteChannel(ctx, after), b.Key, "writes.channel")
			},
		)

		It("Should free each channel of the bindings that an edit removes",
			func(ctx SpecContext) {
				idx, data, cmd := newChannel(ctx, true), newChannel(ctx, false),
					newChannel(ctx, false)
				b := newBroker(rk.Key)
				b.Reads = []broker.Read{sparkplugRead(idx, data)}
				b.EdgeCommands = []broker.EdgeCommand{{
					Group:    "plant",
					EdgeNode: "core",
					Tag:      "rebirth",
					Channel:  cmd,
				}}
				Expect(create(ctx, b)).To(Succeed())
				Expect(setList(ctx, b.Key, "reads", []broker.Read{})).To(Succeed())
				Expect(setList(
					ctx,
					b.Key,
					"edge_commands",
					[]broker.EdgeCommand{},
				)).To(Succeed())
				for _, k := range []channel.Key{data, idx, cmd} {
					Expect(deleteChannel(ctx, k)).To(Succeed())
				}
			})

		It("Should keep the bindings of an edit whose transaction aborts",
			func(ctx SpecContext) {
				before, after := newChannel(ctx, false), newChannel(ctx, false)
				b := newBroker(rk.Key)
				b.Writes = []broker.Write{plainWrite(before)}
				Expect(create(ctx, b)).To(Succeed())
				aborted := errors.New("aborted")
				Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
					if err := l.MQTT.Brokers.NewWriter(tx).Apply(
						ctx,
						b.Key,
						broker.NewSetAction(broker.SetPayload{
							Path:  []string{"writes"},
							Value: []broker.Write{plainWrite(after)},
						}),
					); err != nil {
						return err
					}
					return aborted
				})).To(MatchError(aborted))
				Expect(usesOf(ctx, after)).To(BeEmpty())
				Expect(deleteChannel(ctx, after)).To(Succeed())
				expectRestricted(deleteChannel(ctx, before), b.Key, "writes.channel")
			})

		It("Should refuse the delete of a channel that a broker binds in the same "+
			"transaction", func(ctx SpecContext) {
			k := newChannel(ctx, false)
			b := newBroker(rk.Key)
			b.Writes = []broker.Write{plainWrite(k)}
			err := n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				if err := l.MQTT.Brokers.NewWriter(tx).Create(ctx, &b); err != nil {
					return err
				}
				return l.Channel.NewWriter(tx).Delete(ctx, k, false)
			})
			expectRestricted(err, b.Key, "writes.channel")
		})

		It("Should free the channels of a deleted broker", func(ctx SpecContext) {
			idx, data := newChannel(ctx, true), newChannel(ctx, false)
			b := newBroker(rk.Key)
			b.Reads = []broker.Read{plainRead(idx, data)}
			Expect(create(ctx, b)).To(Succeed())
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return l.MQTT.Brokers.NewWriter(tx).Delete(ctx, b.Key)
			})).To(Succeed())
			Expect(deleteChannel(ctx, data)).To(Succeed())
			Expect(deleteChannel(ctx, idx)).To(Succeed())
		})

		It("Should offer only cancel for a broker in the plan of a delete of its "+
			"channel, and refuse the delete", func(ctx SpecContext) {
			k := newChannel(ctx, false)
			b := newBroker(rk.Key)
			b.Writes = []broker.Write{plainWrite(k)}
			Expect(create(ctx, b)).To(Succeed())
			records := channel.ResourceIDsFromKeys(channel.Keys{k})
			plan := MustSucceed(l.Impact.Plan(ctx, n.DB, records, impact.PlanOptions{}))
			var entry *impact.Entry
			for i := range plan.Entries {
				if plan.Entries[i].Record == broker.ResourceID(b.Key) {
					entry = &plan.Entries[i]
				}
			}
			Expect(entry).ToNot(BeNil())
			Expect(entry.Effect).To(Equal(impact.EffectRestrict))
			Expect(entry.Choices).To(Equal([]impact.Effect{impact.EffectCancel}))
			drop := map[resource.ID]impact.Effect{
				broker.ResourceID(b.Key): impact.EffectDrop,
			}
			Expect(l.Impact.Plan(
				ctx,
				n.DB,
				records,
				impact.PlanOptions{Picks: drop},
			)).Error().To(MatchError(validate.ErrValidation))
			err := n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := l.Impact.Apply(ctx, tx, records, impact.ApplyOptions{
					Picks: map[resource.ID]impact.Effect{
						broker.ResourceID(b.Key): impact.EffectCancel,
					},
				})
				return err
			})
			expectRestricted(err, b.Key, "writes.channel")
			Expect(usesOf(ctx, k)).To(HaveLen(1))
		})
	},
)

var _ = Describe("Check: MQTT brokers stored before their channel references", func() {
	It("Should refuse the delete of a channel that a stored broker binds, and keep "+
		"a binding to a deleted channel through a heal", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		first := MustSucceed(layer.Open(ctx, n))
		rk := rack.Rack{
			Name:         "Plant rack",
			Integrations: []rack.Integration{broker.Integration},
		}
		idx := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		data := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
		}
		folder := group.Group{Name: UniqueChannelName(), Scope: resource.TypeChannel}
		dead := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
		}
		proj := project.Project{Name: "Broker heals"}
		sch := schematic.Schematic{Name: "pid"}
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			if err := first.Rack.NewWriter(tx).Create(ctx, &rk); err != nil {
				return err
			}
			cw := first.Channel.NewWriter(tx)
			if err := cw.Create(ctx, &idx); err != nil {
				return err
			}
			if err := cw.Create(ctx, &data); err != nil {
				return err
			}
			if err := first.Group.NewWriter(tx).Create(ctx, &folder); err != nil {
				return err
			}
			dead.Group = &folder.Key
			if err := cw.Create(ctx, &dead); err != nil {
				return err
			}
			if err := first.Project.NewWriter(tx).Create(ctx, &proj); err != nil {
				return err
			}
			var input schematic.InputNodeConfig
			input.SetDefaults()
			input.StateChannel, input.CommandChannel = dead.Key(), dead.Key()
			sch.Project = &proj.Key
			sch.Nodes = []schematic.Node{{
				Key:    "input",
				Config: schematic.NodeConfig{Variant: input},
			}}
			return first.Schematic.NewWriter(tx).Create(ctx, &sch)
		})).To(Succeed())
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return first.Channel.NewWriter(tx).Delete(ctx, dead.Key(), false)
		})).To(Succeed())
		Expect(first.Close(ctx)).To(Succeed())

		b := newBroker(rk.Key)
		b.Reads = []broker.Read{plainRead(idx.Key(), data.Key())}
		b.Writes = []broker.Write{plainWrite(dead.Key())}
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.WrapWriter[broker.Key, *broker.Broker](tx).Set(ctx, &b)
		})).To(Succeed())

		l := MustOpenContext(layer.Open(ctx, n))
		deleteChannel := func(k channel.Key) error {
			return n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return l.Channel.NewWriter(tx).Delete(ctx, k, false)
			})
		}
		expectRestricted(deleteChannel(data.Key()), b.Key, "reads.channel")
		expectRestricted(deleteChannel(idx.Key()), b.Key, "reads.index")

		live := channel.Channel{
			Name:     dead.Name,
			DataType: telem.Float32T,
			Virtual:  true,
			Group:    &folder.Key,
		}
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Channel.NewWriter(tx).Create(ctx, &live)
		})).To(Succeed())
		var healed schematic.Schematic
		Expect(l.Schematic.NewRetrieve().
			Where(schematic.MatchKeys(sch.Key)).
			Entry(&healed).
			Exec(ctx, n.DB)).To(Succeed())
		Expect(healed.Nodes).To(HaveLen(1))
		state := variantAs[schematic.InputNodeConfig](healed.Nodes[0].Config.Variant)
		Expect(state.StateChannel).To(Equal(live.Key()))
		var got broker.Broker
		Expect(l.MQTT.Brokers.NewRetrieve().
			Where(broker.MatchKeys(b.Key)).
			Entry(&got).
			Exec(ctx, n.DB)).To(Succeed())
		Expect(got.Writes).To(Equal(b.Writes))
		Expect(got.Reads).To(Equal(b.Reads))
	})
})
