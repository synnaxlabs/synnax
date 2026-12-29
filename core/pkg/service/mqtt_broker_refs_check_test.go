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
	// set binds the field to k, and each other channel of its binding to a spare.
	set func(b *broker.Broker, k channel.Key)
	// dir is the direction of the use that the field lists.
	dir channel.Direction
}

func newBroker(rk rack.Key) broker.Broker {
	var b broker.Broker
	b.SetDefaults()
	b.Key, b.Rack = uuid.New(), rk
	b.Name = "Plant broker " + b.Key.String()
	b.Address = net.Address{Host: "localhost"}
	return b
}

func plainRead(ch channel.Key) broker.Read {
	return broker.Read{Variant: broker.PlainRead{
		Topic:   "plant/tc",
		Message: uuid.New(),
		Channel: ch,
	}}
}

func sparkplugRead(ch channel.Key) broker.Read {
	return broker.Read{Variant: broker.SparkplugRead{
		Group:    "plant",
		EdgeNode: "edge",
		Tag:      "tc",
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

var _ = Describe(
	"Check: the channel references of MQTT brokers",
	Ordered,
	ContinueOnFailure,
	func() {
		var (
			n  testutil.Node
			l  *service.Layer
			rk rack.Rack
		)
		newChannel := func(ctx SpecContext) channel.Key {
			GinkgoHelper()
			c := channel.Channel{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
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
		})

		bindings := []TableEntry{
			Entry("the channel of a plain read", brokerBinding{
				set: func(b *broker.Broker, k channel.Key) {
					b.Reads = []broker.Read{plainRead(k)}
				},
				dir: channel.DirectionWrite,
			}),
			Entry("the channel of a Sparkplug read", brokerBinding{
				set: func(b *broker.Broker, k channel.Key) {
					b.Reads = []broker.Read{sparkplugRead(k)}
				},
				dir: channel.DirectionWrite,
			}),
			Entry("the channel of a plain write", brokerBinding{
				set: func(b *broker.Broker, k channel.Key) {
					b.Writes = []broker.Write{plainWrite(k)}
				},
				dir: channel.DirectionRead,
			}),
			Entry("the channel of a whole message write", brokerBinding{
				set: func(b *broker.Broker, k channel.Key) {
					b.Writes = []broker.Write{{Variant: broker.MessageWrite{
						Topic:   "plant/valve",
						Channel: k,
					}}}
				},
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
				dir: channel.DirectionWrite,
			}),
		}

		DescribeTable(
			"Should list a broker in the uses of a channel that it binds, and drop the "+
				"binding when the channel is deleted",
			func(ctx SpecContext, bb brokerBinding) {
				k := newChannel(ctx)
				b := newBroker(rk.Key)
				bb.set(&b, k)
				Expect(create(ctx, b)).To(Succeed())
				Expect(usesOf(ctx, k)).To(Equal([]channel.Use{{
					Holder:    gorp.NewTarget(brokerTable, b.Key),
					Direction: bb.dir,
				}}))
				Expect(deleteChannel(ctx, k)).To(Succeed())
				got := MustSucceed(stored(ctx, b.Key))
				Expect(got.Reads).To(BeEmpty())
				Expect(got.Writes).To(BeEmpty())
				Expect(got.EdgeCommands).To(BeEmpty())
			},
			bindings,
		)

		DescribeTable(
			"Should link a broker to each channel that it binds as a use, never as a "+
				"place",
			func(ctx SpecContext, bb brokerBinding) {
				k := newChannel(ctx)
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
				k := newChannel(ctx)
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
				k := newChannel(ctx)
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
			k := newChannel(ctx)
			b := newBroker(rk.Key)
			b.Reads = []broker.Read{plainRead(k)}
			b.Writes = []broker.Write{plainWrite(k)}
			Expect(create(ctx, b)).To(Succeed())
			holder := gorp.NewTarget(brokerTable, b.Key)
			Expect(usesOf(ctx, k)).To(ConsistOf(
				channel.Use{Holder: holder, Direction: channel.DirectionRead},
				channel.Use{Holder: holder, Direction: channel.DirectionWrite},
			))
		})

		It(
			"Should keep the binding of an edit when the channel that it replaced is "+
				"deleted",
			func(ctx SpecContext) {
				before, after := newChannel(ctx), newChannel(ctx)
				b := newBroker(rk.Key)
				b.Writes = []broker.Write{plainWrite(before)}
				Expect(create(ctx, b)).To(Succeed())
				writes := []broker.Write{plainWrite(after)}
				Expect(setList(ctx, b.Key, "writes", writes)).To(Succeed())
				Expect(usesOf(ctx, before)).To(BeEmpty())
				Expect(deleteChannel(ctx, before)).To(Succeed())
				Expect(MustSucceed(stored(ctx, b.Key)).Writes).To(Equal(writes))
			},
		)

		It("Should free each channel of the bindings that an edit removes",
			func(ctx SpecContext) {
				data, cmd := newChannel(ctx), newChannel(ctx)
				b := newBroker(rk.Key)
				b.Reads = []broker.Read{sparkplugRead(data)}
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
				for _, k := range []channel.Key{data, cmd} {
					Expect(deleteChannel(ctx, k)).To(Succeed())
				}
			})

		It("Should keep the bindings of an edit whose transaction aborts",
			func(ctx SpecContext) {
				before, after := newChannel(ctx), newChannel(ctx)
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
				Expect(MustSucceed(stored(ctx, b.Key)).Writes).To(Equal(b.Writes))
			})

		It("Should drop the binding of a channel that the same transaction deletes",
			func(ctx SpecContext) {
				k := newChannel(ctx)
				b := newBroker(rk.Key)
				b.Writes = []broker.Write{plainWrite(k)}
				Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
					if err := l.MQTT.Brokers.NewWriter(tx).Create(ctx, &b); err != nil {
						return err
					}
					return l.Channel.NewWriter(tx).Delete(ctx, k, false)
				})).To(Succeed())
				Expect(MustSucceed(stored(ctx, b.Key)).Writes).To(BeEmpty())
			})

		It("Should drop each binding of a deleted channel and keep the others",
			func(ctx SpecContext) {
				gone, kept := newChannel(ctx), newChannel(ctx)
				whole := func(topic string, k channel.Key) broker.Write {
					return broker.Write{Variant: broker.MessageWrite{
						Topic:   topic,
						Channel: k,
					}}
				}
				b := newBroker(rk.Key)
				b.Writes = []broker.Write{
					whole("plant/a", gone),
					whole("plant/b", kept),
					whole("plant/c", gone),
				}
				Expect(create(ctx, b)).To(Succeed())
				Expect(deleteChannel(ctx, gone)).To(Succeed())
				Expect(MustSucceed(stored(ctx, b.Key)).Writes).
					To(HaveExactElements(whole("plant/b", kept)))
			})

		It("Should free the channels of a deleted broker", func(ctx SpecContext) {
			data := newChannel(ctx)
			b := newBroker(rk.Key)
			b.Reads = []broker.Read{plainRead(data)}
			Expect(create(ctx, b)).To(Succeed())
			Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return l.MQTT.Brokers.NewWriter(tx).Delete(ctx, b.Key)
			})).To(Succeed())
			Expect(deleteChannel(ctx, data)).To(Succeed())
		})

		It("Should show a broker as detached in the plan of a delete of its channel",
			func(ctx SpecContext) {
				k := newChannel(ctx)
				b := newBroker(rk.Key)
				b.Writes = []broker.Write{plainWrite(k)}
				Expect(create(ctx, b)).To(Succeed())
				plan := MustSucceed(l.Impact.Plan(
					ctx,
					n.DB,
					channel.ResourceIDsFromKeys(channel.Keys{k}),
					impact.PlanOptions{},
				))
				Expect(plan.Entries).To(ContainElement(impact.Entry{
					Record: broker.ResourceID(b.Key),
					Effect: impact.EffectDetach,
				}))
			})
	},
)

var _ = Describe("Check: MQTT brokers stored before their channel references", func() {
	It("Should keep a binding to a deleted channel through a heal, and drop the "+
		"binding of a channel that a person deletes", func(ctx SpecContext) {
		n := testutil.NewNode(ctx)
		first := MustSucceed(layer.Open(ctx, n))
		rk := rack.Rack{
			Name:         "Plant rack",
			Integrations: []rack.Integration{broker.Integration},
		}
		idx := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.TimestampT,
		}
		data := channel.Channel{Name: UniqueChannelName(), DataType: telem.Float32T}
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
		b.Reads = []broker.Read{plainRead(data.Key())}
		b.Writes = []broker.Write{plainWrite(dead.Key())}
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return gorp.WrapWriter[broker.Key, *broker.Broker](tx).Set(ctx, &b)
		})).To(Succeed())

		l := MustOpenContext(layer.Open(ctx, n))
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
		stored := func() (got broker.Broker) {
			GinkgoHelper()
			Expect(l.MQTT.Brokers.NewRetrieve().
				Where(broker.MatchKeys(b.Key)).
				Entry(&got).
				Exec(ctx, n.DB)).To(Succeed())
			return got
		}
		Expect(stored().Writes).To(Equal(b.Writes))
		Expect(stored().Reads).To(Equal(b.Reads))
		Expect(n.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return l.Channel.NewWriter(tx).Delete(ctx, data.Key(), false)
		})).To(Succeed())
		Expect(stored().Writes).To(Equal(b.Writes))
		Expect(stored().Reads).To(BeEmpty())
	})
})
