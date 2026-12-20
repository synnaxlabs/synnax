// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package impact_test

import (
	"fmt"
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	modbustestutil "github.com/synnaxlabs/synnax/pkg/service/modbus/testutil"
	nidevice "github.com/synnaxlabs/synnax/pkg/service/ni/device"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/udp/socket"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Delete", Ordered, func() {
	var (
		layer *service.Layer
		db    *gorp.DB
		proj  project.Project
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		layer = MustOpenContext(svclayer.Open(ctx, node))
		proj = project.Project{Name: "Impact"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Project.NewWriter(tx).Create(ctx, &proj)
		})).To(Succeed())
	})

	createChannel := func(ctx SpecContext, ch channel.Channel) channel.Channel {
		GinkgoHelper()
		ch.Name = UniqueChannelName()
		if ch.DataType == "" {
			ch.DataType, ch.Virtual = telem.Float32T, true
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	exists := func(ctx SpecContext, k channel.Key) bool {
		GinkgoHelper()
		return MustSucceed(layer.Channel.NewRetrieve().
			Where(channel.MatchKeys(k)).
			Exists(ctx, db))
	}
	createTask := func(ctx SpecContext, ch channel.Key) task.Task {
		GinkgoHelper()
		dev := modbustestutil.NewServer(layer.Rack.EmbeddedKey)
		tsk := task.Task{
			Name: "modbus_read",
			Type: "modbus_read",
			Config: msgpack.EncodedJSON{
				"device": dev.Key,
				"channels": []any{map[string]any{
					"type":    "coil",
					"key":     "coil-1",
					"channel": ch,
				}},
			},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Modbus.Servers.NewWriter(tx).Create(ctx, &dev); err != nil {
				return err
			}
			return layer.Task.NewWriter(tx).Create(ctx, &tsk)
		})).To(Succeed())
		return tsk
	}
	createPlot := func(ctx SpecContext, chs ...channel.Key) lineplot.LinePlot {
		GinkgoHelper()
		plot := defaults.Fill(lineplot.LinePlot{Name: "plot", Project: &proj.Key})
		plot.Channels.Y1 = chs
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.LinePlot.NewWriter(tx).Create(ctx, &plot)
		})).To(Succeed())
		return plot
	}
	createSchematic := func(ctx SpecContext, ch channel.Key) schematic.Schematic {
		GinkgoHelper()
		var value schematic.ReadoutNodeConfig
		value.SetDefaults()
		value.Channel = ch
		sch := schematic.Schematic{
			Name:    "pid",
			Project: &proj.Key,
			Nodes: []schematic.Node{{
				Key:    "value",
				Config: schematic.NodeConfig{Variant: value},
			}},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Schematic.NewWriter(tx).Create(ctx, &sch)
		})).To(Succeed())
		return sch
	}
	deleteOf := func(keys ...channel.Key) []resource.ID {
		return channel.ResourceIDsFromKeys(keys)
	}
	applyTo := func(
		ctx SpecContext,
		records []resource.ID,
		opts impact.ApplyOptions,
	) (applied impact.Plan, err error) {
		err = db.WithTx(ctx, func(tx gorp.Tx) error {
			applied, err = layer.Impact.Apply(ctx, tx, records, opts)
			return err
		})
		return applied, err
	}
	apply := func(
		ctx SpecContext,
		opts impact.ApplyOptions,
		keys ...channel.Key,
	) (impact.Plan, error) {
		return applyTo(ctx, deleteOf(keys...), opts)
	}
	entry := func(id resource.ID, effect impact.Effect) impact.Entry {
		e := impact.Entry{Record: id, Effect: effect}
		if effect == impact.EffectRestrict {
			e.Choices = []impact.Effect{impact.EffectCancel}
			if id.Type == resource.TypeTask {
				e.Choices = append(e.Choices, impact.EffectDrop)
			}
			e.Choices = append(e.Choices, impact.EffectDelete)
			e.Default = new(impact.EffectCancel)
		}
		return e
	}

	It(
		"Should return one entry for each record that a delete changes and count the rest",
		func(
			ctx SpecContext,
		) {
			ch := createChannel(ctx, channel.Channel{})
			tsk := createTask(ctx, ch.Key())
			sock := createSocket(ctx, layer, db, ch.Key())
			plot := createPlot(ctx, ch.Key())
			createSchematic(ctx, ch.Key())
			owner := channel.ResourceID(ch.Key())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return layer.Status.NewWriter(tx).Set(ctx, &status.Status[any]{
					Owner:   &owner,
					Name:    "reading",
					Variant: status.VariantSuccess,
					Message: "ok",
					Time:    telem.Now(),
				})
			})).To(Succeed())
			var st status.Status[any]
			Expect(layer.Status.NewRetrieve[any]().
				Where(status.MatchOwners[any](owner)).
				Entry(&st).
				Exec(ctx, db)).To(Succeed())
			p := MustSucceed(apply(ctx, impact.ApplyOptions{
				Picks: picksOf(map[string]impact.Effect{
					task.ResourceID(tsk.Key).String(): impact.EffectDelete,
				}),
			}, ch.Key()))
			Expect(p.Entries).To(ConsistOf(
				entry(task.ResourceID(tsk.Key), impact.EffectRestrict),
				entry(socket.ResourceID(sock.Key), impact.EffectDetach),
				entry(status.ResourceID(st.Key), impact.EffectCascade),
			))
			Expect(p.Kept).To(Equal(uint32(2)))
			Expect(p.Records).To(Equal(deleteOf(ch.Key())))
			Expect(exists(ctx, ch.Key())).To(BeFalse())
			Expect(layer.Task.NewRetrieve().
				Where(task.MatchKeys(tsk.Key)).
				Exists(ctx, db)).To(BeFalse())
			var stored lineplot.LinePlot
			Expect(layer.LinePlot.NewRetrieve().
				Where(lineplot.MatchKeys(plot.Key)).
				Entry(&stored).
				Exec(ctx, db)).To(Succeed())
			Expect(stored.Channels.Y1).To(Equal([]channel.Key{ch.Key()}))
			Expect(readChannelsOf(ctx, layer, db, sock.Key)).To(BeEmpty())
		},
	)

	It(
		"Should refuse a delete with no picks and no token with today's restrict error",
		func(
			ctx SpecContext,
		) {
			ch := createChannel(ctx, channel.Channel{})
			tsk := createTask(ctx, ch.Key())
			Expect(apply(ctx, impact.ApplyOptions{}, ch.Key())).Error().
				To(MatchError(gorp.RestrictError{
					Target:    gorp.NewTarget("channel", ch.Key()),
					Holder:    gorp.NewTarget("modbus_read_config", tsk.Key),
					Reference: "channels.channel",
				}))
			Expect(exists(ctx, ch.Key())).To(BeTrue())
		},
	)

	It(
		"Should apply the defaults with no token when nothing restricts the delete",
		func(
			ctx SpecContext,
		) {
			ch := createChannel(ctx, channel.Channel{})
			sock := createSocket(ctx, layer, db, ch.Key())
			plot := createPlot(ctx, ch.Key())
			sch := createSchematic(ctx, ch.Key())
			applied := MustSucceed(apply(ctx, impact.ApplyOptions{}, ch.Key()))
			Expect(applied).To(Equal(impact.Plan{Records: deleteOf(ch.Key())}))
			Expect(exists(ctx, ch.Key())).To(BeFalse())
			var stored lineplot.LinePlot
			Expect(layer.LinePlot.NewRetrieve().
				Where(lineplot.MatchKeys(plot.Key)).
				Entry(&stored).
				Exec(ctx, db)).To(Succeed())
			Expect(stored.Channels.Y1).To(Equal([]channel.Key{ch.Key()}))
			Expect(readChannelsOf(ctx, layer, db, sock.Key)).To(BeEmpty())
			var kept schematic.Schematic
			Expect(layer.Schematic.NewRetrieve().
				Where(schematic.MatchKeys(sch.Key)).
				Entry(&kept).
				Exec(ctx, db)).To(Succeed())
			value, ok := kept.Nodes[0].Config.Variant.(schematic.ReadoutNodeConfig)
			Expect(ok).To(BeTrue())
			Expect(value.Channel).To(Equal(ch.Key()))
		},
	)

	It(
		"Should delete a task picked for delete with the channel in one transaction",
		func(
			ctx SpecContext,
		) {
			ch := createChannel(ctx, channel.Channel{})
			tsk := createTask(ctx, ch.Key())
			id := task.ResourceID(tsk.Key).String()
			Expect(apply(ctx, impact.ApplyOptions{
				Picks: picksOf(map[string]impact.Effect{id: impact.EffectDelete}),
			}, ch.Key())).Error().ToNot(HaveOccurred())
			Expect(exists(ctx, ch.Key())).To(BeFalse())
			Expect(layer.Task.NewRetrieve().
				Where(task.MatchKeys(tsk.Key)).
				Exists(ctx, db)).To(BeFalse())
		},
	)

	It("Should delete a data channel picked for delete with its index", func(
		ctx SpecContext,
	) {
		index := createChannel(
			ctx,
			channel.Channel{IsIndex: true, DataType: telem.TimestampT},
		)
		data := createChannel(ctx, channel.Channel{
			DataType:   telem.Float32T,
			LocalIndex: index.LocalKey,
		})
		applied := MustSucceed(apply(ctx, impact.ApplyOptions{
			Picks: picksOf(map[string]impact.Effect{
				channel.ResourceID(data.Key()).String(): impact.EffectDelete,
			}),
		}, index.Key()))
		Expect(applied.Entries).To(Equal([]impact.Entry{
			entry(channel.ResourceID(data.Key()), impact.EffectRestrict),
		}))
		Expect(exists(ctx, index.Key())).To(BeFalse())
		Expect(exists(ctx, data.Key())).To(BeFalse())
	})

	It("Should ignore a pick for no entry", func(ctx SpecContext) {
		ch := createChannel(ctx, channel.Channel{})
		applied := MustSucceed(apply(ctx, impact.ApplyOptions{
			Picks: picksOf(map[string]impact.Effect{"task:none": impact.EffectDelete}),
		}, ch.Key()))
		Expect(applied.Entries).To(BeEmpty())
		Expect(exists(ctx, ch.Key())).To(BeFalse())
	})

	DescribeTable("Should refuse a pick of a word that is only an effect",
		func(ctx SpecContext, word impact.Effect) {
			ch := createChannel(ctx, channel.Channel{})
			Expect(layer.Impact.Plan(ctx, db, deleteOf(ch.Key()), impact.PlanOptions{
				Picks: picksOf(map[string]impact.Effect{"task:none": word}),
			})).Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(string(word)+" is not a choice")),
			))
		},
		Entry("restrict", impact.EffectRestrict),
		Entry("cascade", impact.EffectCascade),
		Entry("detach", impact.EffectDetach),
		Entry("rename", impact.EffectRename),
		Entry("update_text", impact.EffectUpdateText),
	)

	It("Should refuse a pick that its entry does not allow", func(ctx SpecContext) {
		ch := createChannel(ctx, channel.Channel{})
		id := socket.ResourceID(createSocket(ctx, layer, db, ch.Key()).Key).String()
		Expect(apply(ctx, impact.ApplyOptions{
			Picks: picksOf(map[string]impact.Effect{id: impact.EffectDelete}),
		}, ch.Key())).Error().To(And(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("entry "+id+" cannot take delete")),
		))
		Expect(exists(ctx, ch.Key())).To(BeTrue())
	})

	DescribeTable("Should delete a task and the channel it uses that a change names",
		func(ctx SpecContext, taskFirst bool) {
			ch := createChannel(ctx, channel.Channel{})
			tsk := createTask(ctx, ch.Key())
			records := []resource.ID{
				channel.ResourceID(ch.Key()),
				task.ResourceID(tsk.Key),
			}
			if taskFirst {
				slices.Reverse(records)
			}
			p := MustSucceed(layer.Impact.Plan(ctx, db, records, impact.PlanOptions{}))
			Expect(p.Entries).To(BeEmpty())
			Expect(applyTo(ctx, records, impact.ApplyOptions{})).
				To(Equal(impact.Plan{Records: records}))
			Expect(exists(ctx, ch.Key())).To(BeFalse())
			Expect(layer.Task.NewRetrieve().
				Where(task.MatchKeys(tsk.Key)).
				Exists(ctx, db)).To(BeFalse())
		},
		Entry("channel first", false),
		Entry("task first", true),
	)

	It("Should offer only cancel on an NI device that uses the channel", func(
		ctx SpecContext,
	) {
		index := createChannel(ctx, channel.Channel{
			DataType: telem.TimestampT,
			IsIndex:  true,
		})
		dev := nidevice.Device{
			Rack:         layer.Rack.EmbeddedKey,
			Name:         "PXI-6255",
			Serial:       new(uuid.New().String()),
			ResourceName: uuid.New().String(),
			Model:        "PXI-6255",
			AnalogInput:  nidevice.AnalogInputPorts{Index: new(index.Key())},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.NI.Devices.NewWriter(tx).Create(ctx, &dev)
		})).To(Succeed())
		id := nidevice.ResourceID(dev.Key)
		p := MustSucceed(layer.Impact.Plan(
			ctx,
			db,
			deleteOf(index.Key()),
			impact.PlanOptions{},
		))
		Expect(p.Entries).To(Equal([]impact.Entry{{
			Record:  id,
			Effect:  impact.EffectRestrict,
			Choices: []impact.Effect{impact.EffectCancel},
			Default: new(impact.EffectCancel),
		}}))
		Expect(apply(ctx, impact.ApplyOptions{}, index.Key())).
			Error().To(BeAssignableToTypeOf(gorp.RestrictError{}))
		Expect(apply(ctx, impact.ApplyOptions{
			Picks: map[resource.ID]impact.Effect{id: impact.EffectDelete},
		}, index.Key())).Error().To(And(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("entry "+id.String()+" cannot take delete")),
		))
		Expect(exists(ctx, index.Key())).To(BeTrue())
		Expect(layer.NI.Devices.NewRetrieve().
			Where(nidevice.MatchKeys(dev.Key)).
			Exists(ctx, db)).To(BeTrue())
	})

	It("Should refuse a task key that is not a UUID in a plan and an apply", func(
		ctx SpecContext,
	) {
		bad := []resource.ID{{Type: resource.TypeTask, Key: "abc"}}
		refused := And(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(`invalid task key "abc"`)),
		)
		Expect(layer.Impact.Plan(ctx, db, bad, impact.PlanOptions{})).
			Error().To(refused)
		Expect(applyTo(ctx, bad, impact.ApplyOptions{})).Error().To(refused)
	})

	It("Should name the pick with the smallest record among the picks it refuses", func(
		ctx SpecContext,
	) {
		ch := createChannel(ctx, channel.Channel{})
		invalid := make(map[resource.ID]impact.Effect, 8)
		for c := 'a'; c <= 'h'; c++ {
			id := resource.ID{Type: resource.TypeTask, Key: string(c)}
			invalid[id] = impact.Effect(
				fmt.Sprintf("keep_%c", c),
			)
		}
		for range 32 {
			Expect(layer.Impact.Plan(
				ctx,
				db,
				deleteOf(ch.Key()),
				impact.PlanOptions{Picks: invalid},
			)).Error().To(MatchError(ContainSubstring("keep_a is not a choice")))
			Expect(apply(ctx, impact.ApplyOptions{Picks: invalid}, ch.Key())).
				Error().To(MatchError(ContainSubstring("keep_a is not a choice")))
		}
		Expect(exists(ctx, ch.Key())).To(BeTrue())
	})

	Describe("Kept", func() {
		// noSchematics is an Allowed that hides each schematic.
		noSchematics := func(id resource.ID) (bool, error) {
			return id.Type != resource.TypeSchematic, nil
		}

		It("Should count only the weak holders that Allowed accepts", func(
			ctx SpecContext,
		) {
			ch := createChannel(ctx, channel.Channel{})
			createSchematic(ctx, ch.Key())
			Expect(layer.Impact.Plan(
				ctx,
				db,
				deleteOf(ch.Key()),
				impact.PlanOptions{},
			)).To(HaveField("Kept", Equal(uint32(1))))
			planned := MustSucceed(layer.Impact.Plan(
				ctx,
				db,
				deleteOf(ch.Key()),
				impact.PlanOptions{Allowed: noSchematics},
			))
			Expect(planned.Kept).To(BeZero())
			applied := MustSucceed(apply(
				ctx,
				impact.ApplyOptions{Token: planned.Token, Allowed: noSchematics},
				ch.Key(),
			))
			Expect(applied.Kept).To(BeZero())
		})

		It("Should fail with the error of Allowed", func(ctx SpecContext) {
			ch := createChannel(ctx, channel.Channel{})
			createSchematic(ctx, ch.Key())
			failed := errors.New("cannot check")
			Expect(layer.Impact.Plan(
				ctx,
				db,
				deleteOf(ch.Key()),
				impact.PlanOptions{
					Allowed: func(resource.ID) (bool, error) { return false, failed },
				},
			)).Error().To(MatchError(failed))
		})
	})

	Describe("Plan and token", func() {
		plan := func(ctx SpecContext, keys ...channel.Key) impact.Plan {
			GinkgoHelper()
			return MustSucceed(layer.Impact.Plan(
				ctx,
				db,
				deleteOf(keys...),
				impact.PlanOptions{},
			))
		}

		It("Should give one state one token and a new holder a new token", func(
			ctx SpecContext,
		) {
			ch := createChannel(ctx, channel.Channel{})
			first := plan(ctx, ch.Key())
			Expect(first.Token).To(HaveLen(16))
			Expect(plan(ctx, ch.Key()).Token).To(Equal(first.Token))
			createSocket(ctx, layer, db, ch.Key())
			Expect(plan(ctx, ch.Key()).Token).ToNot(Equal(first.Token))
		})

		It("Should give two records in either order one token", func(
			ctx SpecContext,
		) {
			a := createChannel(ctx, channel.Channel{})
			b := createChannel(ctx, channel.Channel{})
			Expect(plan(ctx, b.Key(), a.Key()).Token).
				To(Equal(plan(ctx, a.Key(), b.Key()).Token))
		})

		It("Should refuse a stale token with the new plan and write nothing", func(
			ctx SpecContext,
		) {
			ch := createChannel(ctx, channel.Channel{})
			stale := plan(ctx, ch.Key())
			sock := createSocket(ctx, layer, db, ch.Key())
			applied, err := apply(
				ctx,
				impact.ApplyOptions{Token: stale.Token},
				ch.Key(),
			)
			Expect(applied).To(BeZero())
			Expect(err).To(MatchError("the records that the change touches changed"))
			changed, ok := errors.AsType[impact.PlanChangedError](err)
			Expect(ok).To(BeTrue())
			Expect(changed.Plan.Entries).To(Equal([]impact.Entry{
				entry(socket.ResourceID(sock.Key), impact.EffectDetach),
			}))
			Expect(changed.Plan.Token).To(Equal(plan(ctx, ch.Key()).Token))
			Expect(exists(ctx, ch.Key())).To(BeTrue())
		})

		It("Should refuse a stale token with the new plan when a picked entry is gone",
			func(ctx SpecContext) {
				ch := createChannel(ctx, channel.Channel{})
				tsk := createTask(ctx, ch.Key())
				picks := picksOf(map[string]impact.Effect{
					task.ResourceID(tsk.Key).String(): impact.EffectDelete,
				})
				picked := MustSucceed(layer.Impact.Plan(
					ctx,
					db,
					deleteOf(ch.Key()),
					impact.PlanOptions{Picks: picks},
				))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return layer.Task.NewWriter(tx).Delete(ctx, tsk.Key, false)
				})).To(Succeed())
				_, err := apply(
					ctx,
					impact.ApplyOptions{Token: picked.Token, Picks: picks},
					ch.Key(),
				)
				changed, ok := errors.AsType[impact.PlanChangedError](err)
				Expect(ok).To(BeTrue(), "%v", err)
				Expect(changed.Plan.Entries).To(BeEmpty())
				Expect(exists(ctx, ch.Key())).To(BeTrue())
			},
		)

		It("Should refuse a stale token when a picked entry takes a new name, and "+
			"write nothing", func(ctx SpecContext) {
			ch := createChannel(ctx, channel.Channel{})
			tsk := createTask(ctx, ch.Key())
			picks := picksOf(map[string]impact.Effect{
				task.ResourceID(tsk.Key).String(): impact.EffectDelete,
			})
			picked := MustSucceed(layer.Impact.Plan(
				ctx,
				db,
				deleteOf(ch.Key()),
				impact.PlanOptions{Picks: picks},
			))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := layer.Task.NewWriter(tx).Apply(
					ctx,
					tsk.Key,
					task.NewSetAction(task.SetPayload{
						Path:  []string{"name"},
						Value: "renamed_read",
					}),
				)
				return err
			})).To(Succeed())
			applied, err := apply(
				ctx,
				impact.ApplyOptions{Token: picked.Token, Picks: picks},
				ch.Key(),
			)
			Expect(applied).To(BeZero())
			changed := MustBeOk(errors.AsType[impact.PlanChangedError](err))
			Expect(changed.Plan.Entries).To(Equal(picked.Entries))
			Expect(changed.Plan.Token).ToNot(Equal(picked.Token))
			Expect(exists(ctx, ch.Key())).To(BeTrue())
			Expect(layer.Task.NewRetrieve().
				Where(task.MatchKeys(tsk.Key)).
				Exists(ctx, db)).To(BeTrue())
		})

		It("Should leave a pick that the plan does not reach out of the plan and its "+
			"token", func(ctx SpecContext) {
			ch := createChannel(ctx, channel.Channel{})
			createSocket(ctx, layer, db, ch.Key())
			tsk := createTask(ctx, createChannel(ctx, channel.Channel{}).Key())
			picked := MustSucceed(layer.Impact.Plan(
				ctx,
				db,
				deleteOf(ch.Key()),
				impact.PlanOptions{Picks: picksOf(map[string]impact.Effect{
					task.ResourceID(tsk.Key).String(): impact.EffectDelete,
				})},
			))
			Expect(picked).To(Equal(plan(ctx, ch.Key())))
		})

		It("Should plan and apply a current token with no picks", func(
			ctx SpecContext,
		) {
			ch := createChannel(ctx, channel.Channel{})
			sock := createSocket(ctx, layer, db, ch.Key())
			current := plan(ctx, ch.Key())
			applied := MustSucceed(apply(
				ctx,
				impact.ApplyOptions{Token: current.Token},
				ch.Key(),
			))
			Expect(applied.Entries).To(Equal([]impact.Entry{
				entry(socket.ResourceID(sock.Key), impact.EffectDetach),
			}))
			Expect(exists(ctx, ch.Key())).To(BeFalse())
		})

		planOf := func(ctx SpecContext, id resource.ID) impact.Plan {
			GinkgoHelper()
			return MustSucceed(layer.Impact.Plan(
				ctx,
				db,
				[]resource.ID{id},
				impact.PlanOptions{},
			))
		}
		taskKey := func(id resource.ID) task.Key {
			GinkgoHelper()
			return MustSucceed(task.KeysFromResourceIDs([]resource.ID{id}))[0]
		}
		DescribeTable("Should refuse a stale token with the record's new name and "+
			"write nothing",
			func(
				ctx SpecContext,
				create func(SpecContext) resource.ID,
				change func(SpecContext, gorp.Tx, resource.ID) (string, error),
			) {
				id := create(ctx)
				stale := planOf(ctx, id)
				Expect(planOf(ctx, id)).To(Equal(stale))
				var name string
				Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
					name, err = change(ctx, tx, id)
					return err
				})).To(Succeed())
				applied, err := applyTo(
					ctx,
					[]resource.ID{id},
					impact.ApplyOptions{Token: stale.Token},
				)
				Expect(applied).To(BeZero())
				changed := MustBeOk(errors.AsType[impact.PlanChangedError](err))
				Expect(changed.Plan.Token).ToNot(Equal(stale.Token))
				Expect(changed.Plan).To(Equal(planOf(ctx, id)))
				Expect(MustSucceed(layer.Resource.Names(ctx, db, []resource.ID{id}))).
					To(Equal([]string{name}))
			},
			Entry("when another viewer renames a channel",
				func(ctx SpecContext) resource.ID {
					return channel.ResourceID(
						createChannel(ctx, channel.Channel{}).Key(),
					)
				},
				func(ctx SpecContext, tx gorp.Tx, id resource.ID) (string, error) {
					name := UniqueChannelName()
					key := MustSucceed(channel.ParseKey(id.Key))
					return name, layer.Channel.NewWriter(tx).
						Rename(ctx, key, name, false)
				},
			),
			Entry("when another viewer renames a task",
				func(ctx SpecContext) resource.ID {
					ch := createChannel(ctx, channel.Channel{})
					return task.ResourceID(createTask(ctx, ch.Key()).Key)
				},
				func(ctx SpecContext, tx gorp.Tx, id resource.ID) (string, error) {
					name := "renamed_read"
					_, err := layer.Task.NewWriter(tx).Apply(
						ctx,
						taskKey(id),
						task.NewSetAction(task.SetPayload{
							Path:  []string{"name"},
							Value: name,
						}),
					)
					return name, err
				},
			),
			Entry("when another viewer deletes a task",
				func(ctx SpecContext) resource.ID {
					ch := createChannel(ctx, channel.Channel{})
					return task.ResourceID(createTask(ctx, ch.Key()).Key)
				},
				func(ctx SpecContext, tx gorp.Tx, id resource.ID) (string, error) {
					return "", layer.Task.NewWriter(tx).Delete(ctx, taskKey(id), false)
				},
			),
		)
	})
})
