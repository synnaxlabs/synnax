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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	modbustestutil "github.com/synnaxlabs/synnax/pkg/service/modbus/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Uses", func() {
	var (
		u     user.User
		ch    channel.Channel
		dev   server.Server
		devID resource.ID
		tsk   task.Task
		sch   schematic.Schematic
	)
	BeforeEach(func(ctx SpecContext) {
		u = CreateUser(ctx, db, layer)
		ch = createChannel(ctx, telem.Float32T)
		dev = modbustestutil.NewServer(layer.Rack.EmbeddedKey)
		devID = server.ResourceID(dev.Key)
		sch = createSchematic(ctx, ch.Key())
		tsk = modbustestutil.NewReadTask(dev.Key, ch.Key())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Modbus.Servers.NewWriter(tx).Create(ctx, &dev); err != nil {
				return err
			}
			return layer.Task.NewWriter(tx).Create(ctx, &tsk)
		})).To(Succeed())
	})

	grant := func(ctx SpecContext, types ...resource.Type) {
		GinkgoHelper()
		ids := make([]resource.ID, len(types))
		for i, t := range types {
			ids[i] = resource.ID{Type: t}
		}
		GrantRetrieve(ctx, db, layer, u, ids...)
	}

	retrieveKey := func(
		ctx SpecContext,
		key channel.Key,
		uses bool,
	) apichannel.Channel {
		GinkgoHelper()
		res := MustSucceed(retrieveChannels(
			AuthedCtx(ctx, u),
			apichannel.RetrieveRequest{
				Where:       &channel.Where{Key: &filter.Set[channel.Key]{Eq: &key}},
				IncludeUses: uses,
			},
		))
		Expect(res.Channels).To(HaveLen(1))
		return res.Channels[0]
	}

	retrieve := func(ctx SpecContext, uses bool) apichannel.Channel {
		GinkgoHelper()
		return retrieveKey(ctx, ch.Key(), uses)
	}

	It(
		"Should list each record that uses the channel, with a task config as its task",
		func(
			ctx SpecContext,
		) {
			grant(ctx, resource.TypeChannel, resource.TypeTask, resource.TypeSchematic)
			Expect(retrieve(ctx, true).Uses).To(ConsistOf(
				apichannel.Use{
					ID:        tsk.ResourceID(),
					Direction: channel.DirectionWrite,
					Points:    []apichannel.Point{{Address: "Coil 0"}},
				},
				apichannel.Use{
					ID:        sch.ResourceID(),
					Direction: channel.DirectionRead,
					Points:    []apichannel.Point{},
				},
			))
		},
	)

	Describe("Points", func() {
		var (
			// repeated is on two registers of plant, with single between them.
			repeated, single channel.Channel
			plant            task.Task
		)
		BeforeEach(func(ctx SpecContext) {
			repeated = createChannel(ctx, telem.Float32T)
			single = createChannel(ctx, telem.Float32T)
			plant = task.Task{
				Name: uuid.New().String(),
				Type: "modbus_write",
				Config: msgpack.EncodedJSON{
					"device": dev.Key,
					"channels": []any{
						map[string]any{
							"type":     "holding_register",
							"key":      "a",
							"address":  40,
							"channel":  repeated.Key(),
							"disabled": true,
						},
						map[string]any{
							"type":    "holding_register",
							"key":     "b",
							"address": 7,
							"channel": single.Key(),
						},
						map[string]any{
							"type":    "coil",
							"key":     "c",
							"address": 3,
							"channel": repeated.Key(),
						},
					},
				},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Task.NewWriter(tx).Create(ctx, &plant)
			})).To(Succeed())
		})

		It(
			"Should give a use by a task each point of the channel, in the order of the "+
				"config",
			func(ctx SpecContext) {
				grant(ctx, resource.TypeChannel, resource.TypeTask, devID.Type)
				Expect(retrieveKey(ctx, repeated.Key(), true).Uses).To(ConsistOf(
					apichannel.Use{
						ID:        plant.ResourceID(),
						Direction: channel.DirectionRead,
						Points: []apichannel.Point{
							{
								Device:   &devID,
								Address:  "Holding register 40",
								Disabled: true,
							},
							{Device: &devID, Address: "Coil 3"},
						},
					},
				))
			},
		)

		It("Should give each channel of a page its own points", func(ctx SpecContext) {
			grant(ctx, resource.TypeChannel, resource.TypeTask, devID.Type)
			res := MustSucceed(retrieveChannels(
				AuthedCtx(ctx, u),
				apichannel.RetrieveRequest{
					Where: &channel.Where{Key: &filter.Set[channel.Key]{
						In: channel.Keys{ch.Key(), single.Key(), repeated.Key()},
					}},
					IncludeUses: true,
				},
			))
			points := make(map[channel.Key][]string, len(res.Channels))
			for _, c := range res.Channels {
				for _, use := range c.Uses {
					for _, p := range use.Points {
						points[c.Key] = append(points[c.Key], p.Address)
					}
				}
			}
			Expect(points).To(Equal(map[channel.Key][]string{
				ch.Key():       {"Coil 0"},
				single.Key():   {"Holding register 7"},
				repeated.Key(): {"Holding register 40", "Coil 3"},
			}))
		})

		It("Should leave out a device the caller cannot retrieve and keep the address",
			func(ctx SpecContext) {
				other := modbustestutil.NewServer(layer.Rack.EmbeddedKey)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return layer.Modbus.Servers.NewWriter(tx).Create(ctx, &other)
				})).To(Succeed())
				grant(ctx, resource.TypeChannel, resource.TypeTask)
				GrantRetrieve(ctx, db, layer, u, server.ResourceID(other.Key))
				Expect(retrieveKey(ctx, single.Key(), true).Uses).To(ConsistOf(
					apichannel.Use{
						ID:        plant.ResourceID(),
						Direction: channel.DirectionRead,
						Points:    []apichannel.Point{{Address: "Holding register 7"}},
					},
				))
			},
		)

		It("Should leave out a task the caller cannot retrieve, though its device is "+
			"readable", func(ctx SpecContext) {
			grant(ctx, resource.TypeChannel, devID.Type)
			Expect(retrieveKey(ctx, single.Key(), true).Uses).To(BeEmpty())
		})
	})

	It("Should list an Arc and its deployed task, through its drift record, as uses",
		func(ctx SpecContext) {
			grant(ctx, resource.TypeChannel, resource.TypeTask, resource.TypeArc)
			out := createChannel(ctx, telem.Float32T)
			a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
				Name: uuid.New().String(),
				Source: arc.Source{Variant: arc.TextSource{
					Text: text.Text{Raw: ch.Handle + " -> " + out.Handle},
				}},
			}}}
			var deployed *task.Task
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				w := layer.Arc.NewWriter(tx)
				if err = w.Create(ctx, &a); err != nil {
					return err
				}
				deployed, err = w.UpdateTask(
					ctx,
					a.Base().Key,
					arc.TaskUpdate{Rack: new(layer.Rack.EmbeddedKey)},
				)
				return err
			})).To(Succeed())
			// The Driver takes the program at its configure.
			MustSucceed(layer.Arc.DeployProgram(
				ctx,
				a.Base().Key,
				layer.Rack.EmbeddedKey,
			))
			Expect(retrieve(ctx, true).Uses).To(ContainElements(
				apichannel.Use{
					ID:        a.ResourceID(),
					Direction: channel.DirectionRead,
					Points:    []apichannel.Point{},
				},
				apichannel.Use{
					ID:        deployed.ResourceID(),
					Direction: channel.DirectionRead,
					Points:    []apichannel.Point{},
				},
			))
		})

	It("Should leave out a record the caller cannot retrieve", func(ctx SpecContext) {
		grant(ctx, resource.TypeChannel, resource.TypeTask)
		Expect(retrieve(ctx, true).Uses).To(ConsistOf(
			apichannel.Use{
				ID:        tsk.ResourceID(),
				Direction: channel.DirectionWrite,
				Points:    []apichannel.Point{{Address: "Coil 0"}},
			},
		))
	})

	It("Should return empty uses for a channel that nothing uses", func(
		ctx SpecContext,
	) {
		grant(ctx, resource.TypeChannel)
		unused := retrieveKey(ctx, createChannel(ctx, telem.Float32T).Key(), true)
		Expect(unused.Uses).ToNot(BeNil())
		Expect(unused.Uses).To(BeEmpty())
	})

	It("Should leave uses out when the request does not ask for them", func(
		ctx SpecContext,
	) {
		grant(ctx, resource.TypeChannel, resource.TypeTask, resource.TypeSchematic)
		Expect(retrieve(ctx, false).Uses).To(BeNil())
	})
})

var _ = Describe("Built-in channels", func() {
	var builtin channel.Channel
	BeforeEach(func(ctx SpecContext) {
		builtin = channel.Channel{
			Handle:     UniqueChannelName(),
			DataType: telem.JSONT,
			Virtual:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Declare(ctx, &builtin)
		})).To(Succeed())
	})

	It("Should report a built-in channel as built-in", func(ctx SpecContext) {
		u := CreateUser(ctx, db, layer)
		GrantRetrieve(ctx, db, layer, u, channel.ResourceID(builtin.Key()))
		res := MustSucceed(
			retrieveChannels(AuthedCtx(ctx, u), apichannel.RetrieveRequest{
				Where: &channel.Where{
					Key: &filter.Set[channel.Key]{Eq: new(builtin.Key())},
				},
			}),
		)
		Expect(res.Channels).To(HaveLen(1))
		Expect(res.Channels[0].Builtin).To(BeTrue())
	})

	retrieveBuiltin := func(ctx SpecContext, u user.User) []apichannel.Channel {
		GinkgoHelper()
		return MustSucceed(retrieveChannels(
			AuthedCtx(ctx, u),
			apichannel.RetrieveRequest{
				Where: &channel.Where{Builtin: &filter.Bool{Eq: new(true)}},
			},
		)).Channels
	}

	It("Should list each built-in channel through the built-in filter", func(
		ctx SpecContext,
	) {
		u := CreateUser(ctx, db, layer)
		GrantRetrieve(ctx, db, layer, u, resource.ID{Type: resource.TypeChannel})
		plain := createChannel(ctx, telem.JSONT)
		chs := retrieveBuiltin(ctx, u)
		keys := make([]channel.Key, 0, len(chs))
		for _, ch := range chs {
			Expect(ch.Builtin).To(BeTrue())
			keys = append(keys, ch.Key)
		}
		Expect(keys).To(ContainElement(builtin.Key()))
		Expect(keys).ToNot(ContainElement(plain.Key()))
	})

	It("Should leave out the built-in channels a subject cannot retrieve", func(
		ctx SpecContext,
	) {
		u := CreateUser(ctx, db, layer)
		Expect(retrieveBuiltin(ctx, u)).To(BeEmpty())
	})
})
