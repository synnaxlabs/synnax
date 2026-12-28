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
	"fmt"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/kafka"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// The records of a table with no owner count as global, so their links to records of a
// project are refused. A new table that forgets its owner fails here.
var _ = Describe("Tables with links to records of a project", func() {
	It("Should each have an owner, except labels, ranges, and the records of deployed "+
		"programs", func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		MustOpenContext(svclayer.Open(ctx, node))
		var (
			owned   = make(set.Set[string])
			holders = make(set.Set[string])
			tables  = node.DB.ReferencedTables()
		)
		for _, table := range tables {
			for _, ref := range node.DB.References(table) {
				if ref.Owner {
					owned.Add(ref.ID.Table)
				}
			}
		}
		for _, table := range tables {
			if !owned.Contains(table) {
				continue
			}
			for _, ref := range node.DB.References(table) {
				if ref.Kind == gorp.Use {
					holders.Add(ref.ID.Table)
				}
			}
		}
		Expect(holders.Difference(owned).Slice()).
			To(ConsistOf("label", "range", arc.DriftTable))
	})
})

var _ = Describe("Links between projects", Ordered, func() {
	var (
		layer          *service.Layer
		db             *gorp.DB
		stand3, stand4 project.Project
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		layer = MustOpenContext(svclayer.Open(ctx, node))
	})
	BeforeEach(func(ctx SpecContext) {
		stand3 = project.Project{Name: "stand_3 " + uuid.New().String()}
		stand4 = project.Project{Name: "stand_4 " + uuid.New().String()}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := layer.Project.NewWriter(tx)
			if err := w.Create(ctx, &stand3); err != nil {
				return err
			}
			return w.Create(ctx, &stand4)
		})).To(Succeed())
	})

	createColor := func(ctx SpecContext, p *project.Key, g *group.Key) color.Named {
		GinkgoHelper()
		n := color.Named{Name: uuid.New().String(), Project: p, Group: g}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Color.NewWriter(tx).Create(ctx, &n)
		})).To(Succeed())
		return n
	}
	// saveEnumeration creates an enumeration in p whose entry has the color with key.
	saveEnumeration := func(ctx SpecContext, p *project.Key, key color.Key) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Enumeration.NewWriter(tx).
				CreateMany(ctx, []enumeration.Enumeration{{
					Name:    uuid.New().String(),
					Project: p,
					Entries: []enumeration.Entry{{
						Key:   "open",
						Name:  "Open",
						Value: 1,
						Color: &color.Ref{Variant: color.NamedRef{Key: key}},
					}},
				}})
		})
	}
	createChannel := func(ctx SpecContext, p *project.Key) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float64T,
			Virtual:  true,
			Project:  p,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	moveChannel := func(ctx SpecContext, k channel.Key, p project.Project) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := layer.Channel.NewWriter(tx).Apply(
				ctx,
				k,
				channel.NewSetAction(channel.SetPayload{
					Path: []string{"project"}, Value: p.Key,
				}),
			)
			return err
		})
	}
	// saveSchematic creates a schematic in p that holds one select with cfg.
	saveSchematic := func(
		ctx SpecContext,
		p project.Project,
		cfg schematic.SelectNodeConfig,
	) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Schematic.NewWriter(tx).Create(ctx, &schematic.Schematic{
				Name:    uuid.New().String(),
				Project: &p.Key,
				Nodes: []schematic.Node{{
					Key:    "select",
					Config: defaults.Fill(schematic.NodeConfig{Variant: cfg}),
				}},
			})
		})
	}
	// crossedLink matches the error of a link to target, a record of owner.
	crossedLink := func(target resource.ID, owner project.Project) types.GomegaMatcher {
		return SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(fmt.Sprintf(
				"cannot reference %s %s of project %s",
				target.Type,
				target.Key,
				owner.Key,
			))),
		)
	}

	It("Should refuse a schematic that uses an enumeration of another project", func(
		ctx SpecContext,
	) {
		enums := []enumeration.Enumeration{
			{Name: "Breaker " + uuid.New().String(), Project: &stand4.Key},
			{Name: "Vent " + uuid.New().String(), Project: &stand3.Key},
			{Name: "Shared " + uuid.New().String()},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Enumeration.NewWriter(tx).CreateMany(ctx, enums)
		})).To(Succeed())
		save := func(key enumeration.Key) error {
			return saveSchematic(ctx, stand3, schematic.SelectNodeConfig{
				Enumeration: &key,
			})
		}
		Expect(save(enums[0].Key)).
			To(crossedLink(enumeration.ResourceID(enums[0].Key), stand4))
		Expect(save(enums[1].Key)).To(Succeed())
		Expect(save(enums[2].Key)).To(Succeed())
	})

	It("Should refuse a schematic of stand_3 that links a channel of stand_4", func(
		ctx SpecContext,
	) {
		foreign := createChannel(ctx, &stand4.Key)
		save := func(ch channel.Channel) error {
			return saveSchematic(ctx, stand3, schematic.SelectNodeConfig{
				StateChannel:   ch.Key(),
				CommandChannel: ch.Key(),
			})
		}
		Expect(save(foreign)).To(crossedLink(channel.ResourceID(foreign.Key()), stand4))
		Expect(save(createChannel(ctx, &stand3.Key))).To(Succeed())
		Expect(save(createChannel(ctx, nil))).To(Succeed())
	})

	It("Should refuse a move of a channel away from the schematic that links it", func(
		ctx SpecContext,
	) {
		ch := createChannel(ctx, nil)
		Expect(saveSchematic(ctx, stand3, schematic.SelectNodeConfig{
			StateChannel: ch.Key(),
		})).To(Succeed())
		Expect(moveChannel(ctx, ch.Key(), stand4)).
			To(crossedLink(channel.ResourceID(ch.Key()), stand4))
		Expect(moveChannel(ctx, ch.Key(), stand3)).To(Succeed())
		Expect(moveChannel(ctx, ch.Key(), stand4)).
			To(crossedLink(channel.ResourceID(ch.Key()), stand4))
	})

	It("Should check a calculation's inputs against the project of its output", func(
		ctx SpecContext,
	) {
		input := createChannel(ctx, nil)
		calc := calculation.Calculation{Expression: "return " + input.Name}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := layer.Calculation.NewWriter(tx).CreateOutput(
				ctx,
				&calc,
				channel.Channel{Name: UniqueChannelName(), Project: &stand3.Key},
			)
			return err
		})).To(Succeed())
		Expect(moveChannel(ctx, input.Key(), stand4)).
			To(crossedLink(channel.ResourceID(input.Key()), stand4))
		Expect(moveChannel(ctx, input.Key(), stand3)).To(Succeed())
		Expect(moveChannel(ctx, calc.Output, stand4)).
			To(crossedLink(channel.ResourceID(input.Key()), stand3))
	})

	It("Should refuse a global record that uses a record of a project", func(
		ctx SpecContext,
	) {
		n := createColor(ctx, &stand3.Key, nil)
		Expect(saveEnumeration(ctx, nil, n.Key)).
			To(crossedLink(color.ResourceID(n.Key), stand3))
		Expect(saveEnumeration(ctx, &stand3.Key, n.Key)).To(Succeed())
	})

	It("Should refuse a task whose config uses an ICD of another project", func(
		ctx SpecContext,
	) {
		save := func(ic icd.ICD) error {
			return db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Task.NewWriter(tx).Create(ctx, &task.Task{
					Type:    kafka.WriteTaskType,
					Name:    uuid.New().String(),
					Project: &stand3.Key,
					Config: msgpack.EncodedJSON{"targets": []any{
						map[string]any{
							"key":   "plant",
							"topic": "plant",
							"icd":   ic.Key.String(),
							"message": map[string]any{
								"message": ic.Messages[0].Key.String(),
							},
						},
					}},
				})
			})
		}
		create := func(p project.Project) icd.ICD {
			GinkgoHelper()
			ic := icd.ICD{
				Name:    uuid.New().String(),
				Project: &p.Key,
				Messages: []icd.Message{{
					Key:     uuid.New(),
					Name:    "Setpoints",
					Payload: icd.Payload{Variant: icd.JSONPayload{}},
				}},
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.ICD.NewWriter(tx).Create(ctx, &ic)
			})).To(Succeed())
			return ic
		}
		foreign := create(stand4)
		Expect(save(foreign)).To(crossedLink(icd.ResourceID(foreign.Key), stand4))
		Expect(save(create(stand3))).To(Succeed())
	})

	It("Should check a task config against the project that the same batch sets", func(
		ctx SpecContext,
	) {
		ic := icd.ICD{
			Name:    uuid.New().String(),
			Project: &stand4.Key,
			Messages: []icd.Message{{
				Key:     uuid.New(),
				Name:    "Setpoints",
				Payload: icd.Payload{Variant: icd.JSONPayload{}},
			}},
		}
		tsk := task.Task{
			Type:    kafka.WriteTaskType,
			Name:    uuid.New().String(),
			Project: &stand3.Key,
			Config:  msgpack.EncodedJSON{"targets": []any{}},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.ICD.NewWriter(tx).Create(ctx, &ic); err != nil {
				return err
			}
			return layer.Task.NewWriter(tx).Create(ctx, &tsk)
		})).To(Succeed())
		use := task.NewSetAction(task.SetPayload{
			Path: []string{"config", "targets"},
			Value: []any{map[string]any{
				"key":     "plant",
				"topic":   "plant",
				"icd":     ic.Key.String(),
				"message": map[string]any{"message": ic.Messages[0].Key.String()},
			}},
		})
		move := task.NewSetAction(task.SetPayload{
			Path:  []string{"project"},
			Value: stand4.Key,
		})
		apply := func(acts ...task.Action) error {
			return db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := layer.Task.NewWriter(tx).Apply(ctx, tsk.Key, acts...)
				return err
			})
		}
		Expect(apply(use)).To(crossedLink(icd.ResourceID(ic.Key), stand4))
		Expect(apply(use, move)).To(Succeed())
		Expect(apply(task.NewSetAction(task.SetPayload{
			Path:  []string{"project"},
			Value: stand3.Key,
		}))).To(crossedLink(icd.ResourceID(ic.Key), stand4))
	})

	Describe("NI devices", func() {
		createChassis := func(ctx SpecContext, p *project.Key) chassis.Key {
			GinkgoHelper()
			c := chassis.Chassis{
				Rack:         layer.Rack.EmbeddedKey,
				Name:         uuid.New().String(),
				Serial:       uuid.New().String(),
				ResourceName: uuid.New().String(),
				Model:        "PXIe-1071",
				Project:      p,
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.NI.Chassis.NewWriter(tx).Create(ctx, &c)
			})).To(Succeed())
			return c.Key
		}
		// saveDevice creates a device in the chassis in that reads port 0 into ch.
		saveDevice := func(ctx SpecContext, in chassis.Key, ch channel.Channel) error {
			return db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.NI.Devices.NewWriter(tx).Create(ctx, &device.Device{
					Rack:         layer.Rack.EmbeddedKey,
					Name:         uuid.New().String(),
					Serial:       new(uuid.New().String()),
					ResourceName: uuid.New().String(),
					Model:        "PXI-6255",
					Chassis:      &in,
					AnalogInput: device.AnalogInputPorts{
						Channels: map[uint16]channel.Key{0: ch.Key()},
					},
				})
			})
		}

		It("Should refuse a port on a channel of another project", func(
			ctx SpecContext,
		) {
			in := createChassis(ctx, &stand3.Key)
			foreign := createChannel(ctx, &stand4.Key)
			Expect(saveDevice(ctx, in, foreign)).
				To(crossedLink(channel.ResourceID(foreign.Key()), stand4))
			Expect(saveDevice(ctx, in, createChannel(ctx, &stand3.Key))).To(Succeed())
			Expect(saveDevice(ctx, in, createChannel(ctx, nil))).To(Succeed())
		})

		It("Should refuse a chassis move away from the channels of its device", func(
			ctx SpecContext,
		) {
			move := func(key chassis.Key, p project.Project) error {
				return db.WithTx(ctx, func(tx gorp.Tx) error {
					return layer.NI.Chassis.NewWriter(tx).Apply(
						ctx,
						key,
						chassis.NewSetAction(chassis.SetPayload{
							Path: []string{"project"}, Value: p.Key,
						}),
					)
				})
			}
			wired, shared := createChassis(ctx, &stand3.Key), createChassis(ctx, nil)
			ch := createChannel(ctx, &stand3.Key)
			Expect(saveDevice(ctx, wired, ch)).To(Succeed())
			Expect(saveDevice(ctx, shared, createChannel(ctx, nil))).To(Succeed())
			Expect(move(wired, stand4)).
				To(crossedLink(channel.ResourceID(ch.Key()), stand3))
			Expect(move(shared, stand4)).To(Succeed())
		})
	})

	It("Should let a range use the color of any project", func(ctx SpecContext) {
		for _, p := range []project.Project{stand3, stand4} {
			n := createColor(ctx, &p.Key, nil)
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Ranger.NewWriter(tx).Create(ctx, &ranger.Range{
					Name:      uuid.New().String(),
					TimeRange: telem.TimeRange{Start: 1, End: 2},
					Color:     &color.Ref{Variant: color.NamedRef{Key: n.Key}},
				})
			})).To(Succeed())
		}
	})

	It("Should refuse a folder move that leaves a link into another project", func(
		ctx SpecContext,
	) {
		palette := group.Group{Name: uuid.New().String(), Scope: resource.TypeColor}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Group.NewWriter(tx).Create(ctx, &palette)
		})).To(Succeed())
		n := createColor(ctx, nil, &palette.Key)
		Expect(saveEnumeration(ctx, &stand3.Key, n.Key)).To(Succeed())
		move := func(p project.Project) error {
			return db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Group.NewWriter(tx).
					SetParent(ctx, new(project.ResourceID(p.Key)), palette.Key)
			})
		}
		Expect(move(stand4)).To(crossedLink(color.ResourceID(n.Key), stand4))
		Expect(move(stand3)).To(Succeed())
	})
})
