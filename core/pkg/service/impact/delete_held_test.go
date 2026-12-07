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
	"math/rand/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Delete of a held channel", Ordered, ContinueOnFailure, func() {
	var (
		layer *service.Layer
		db    *gorp.DB
		proj  project.Project
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db = node.DB
		layer = MustOpenContext(svctestutil.OpenLayer(ctx, node))
		proj = project.Project{Name: "Impact delete"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Project.NewWriter(tx).Create(ctx, &proj)
		})).To(Succeed())
	})

	createChannel := func(ctx SpecContext, ch channel.Channel) channel.Channel {
		GinkgoHelper()
		if ch.Name == "" {
			ch.Name = UniqueChannelName()
		}
		if ch.DataType == "" {
			ch.DataType, ch.Virtual = telem.Float32T, true
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return layer.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	createCalculated := func(ctx SpecContext) channel.Channel {
		GinkgoHelper()
		return MustSucceed(calctestutil.Creator{
			DB:          db,
			Channel:     layer.Channel,
			Calculation: layer.Calculation,
		}.Create(ctx, calctestutil.Calculation{
			Name:       UniqueChannelName(),
			Expression: "return 1 + 1",
		}))
	}
	exists := func(ctx SpecContext, keys ...channel.Key) bool {
		GinkgoHelper()
		n := MustSucceed(layer.Channel.NewRetrieve().
			Where(channel.MatchKeys(keys...)).
			Count(ctx, db))
		return n == len(keys)
	}
	taskExists := func(ctx SpecContext, k task.Key) bool {
		GinkgoHelper()
		return MustSucceed(layer.Task.NewRetrieve().
			Where(task.MatchKeys(k)).
			Exists(ctx, db))
	}
	keyWithPrefix := func(prefix string) task.Key {
		return uuid.MustParse(fmt.Sprintf("%s-%012x", prefix, rand.Uint64()>>16))
	}
	// createModbusTask creates a modbus task of typ ("modbus_read" or "modbus_write")
	// with key that holds each of chs. A nil key takes a random one.
	createModbusTask := func(
		ctx SpecContext,
		typ string,
		key task.Key,
		chs ...channel.Key,
	) task.Task {
		GinkgoHelper()
		dev := device.Device{
			Key:      UniqueChannelName(),
			Rack:     layer.Rack.EmbeddedKey,
			Name:     "plc",
			Make:     "modbus",
			Model:    "modbus",
			Location: "127.0.0.1:502",
		}
		entries := make([]any, len(chs))
		for i, ch := range chs {
			entries[i] = map[string]any{
				"type":    "coil",
				"key":     fmt.Sprintf("coil-%d", i),
				"address": i,
				"channel": ch,
			}
		}
		tsk := task.Task{
			Key:  key,
			Name: typ,
			Type: typ,
			Config: msgpack.EncodedJSON{
				"device":   dev.Key,
				"channels": entries,
			},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := layer.Device.NewWriter(tx).Create(ctx, &dev); err != nil {
				return err
			}
			return layer.Task.NewWriter(tx).Create(ctx, &tsk)
		})).To(Succeed())
		return tsk
	}
	createTask := func(ctx SpecContext, chs ...channel.Key) task.Task {
		GinkgoHelper()
		return createModbusTask(ctx, "modbus_read", uuid.Nil(), chs...)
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
	retrievePlot := func(ctx SpecContext, k lineplot.Key) lineplot.LinePlot {
		GinkgoHelper()
		var stored lineplot.LinePlot
		Expect(layer.LinePlot.NewRetrieve().
			Where(lineplot.MatchKeys(k)).
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		return stored
	}
	deleteOf := func(keys ...channel.Key) []resource.ID {
		return channel.ResourceIDsFromKeys(keys)
	}
	apply := func(
		ctx SpecContext,
		picks map[string]impact.Effect,
		keys ...channel.Key,
	) (applied impact.Plan, err error) {
		err = db.WithTx(ctx, func(tx gorp.Tx) error {
			applied, err = layer.Impact.Apply(
				ctx,
				tx,
				deleteOf(keys...),
				impact.ApplyOptions{Picks: picksOf(picks)},
			)
			return err
		})
		return applied, err
	}
	// deleteManyErr returns the error of the delete that the channel route ran before
	// it went through Apply, in a transaction that it then aborts.
	deleteManyErr := func(ctx SpecContext, keys ...channel.Key) error {
		GinkgoHelper()
		tx := db.OpenTx()
		defer func() { Expect(tx.Close()).To(Succeed()) }()
		return Delete(ctx, layer.Channel, tx, keys...)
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

	Describe("Calculated channel index", func() {
		It("Should list a line plot that loses the index of a deleted calculated "+
			"channel", func(ctx SpecContext) {
			calc := createCalculated(ctx)
			Expect(calc.LocalIndex).ToNot(BeZero())
			plot := createPlot(ctx, calc.Index())
			tsk := createTask(ctx, calc.Key())
			applied := MustSucceed(apply(
				ctx,
				map[string]impact.Effect{
					task.ResourceID(tsk.Key).String(): impact.EffectDelete,
				},
				calc.Key(),
			))
			Expect(exists(ctx, calc.Index())).To(BeFalse())
			Expect(retrievePlot(ctx, plot.Key).Channels.Y1).To(BeEmpty())
			Expect(applied.Entries).To(ContainElement(
				entry(lineplot.ResourceID(plot.Key), impact.EffectDetach),
			))
		})

		It("Should let a caller pick to delete a task that holds the index of a "+
			"deleted calculated channel", func(ctx SpecContext) {
			calc := createCalculated(ctx)
			tsk := createTask(ctx, calc.Index())
			id := task.ResourceID(tsk.Key).String()
			Expect(apply(
				ctx,
				map[string]impact.Effect{id: impact.EffectDelete},
				calc.Key(),
			)).Error().ToNot(HaveOccurred())
			Expect(exists(ctx, calc.Key())).To(BeFalse())
			Expect(taskExists(ctx, tsk.Key)).To(BeFalse())
		})
	})

	Describe("Built-in channel", func() {
		It("Should refuse a built-in channel that a task holds as DeleteMany does",
			func(ctx SpecContext) {
				var internal []channel.Channel
				Expect(layer.Channel.NewRetrieve().
					Where(channel.MatchBuiltin(true)).
					Entries(&internal).
					Exec(ctx, db)).To(Succeed())
				builtins := channel.KeysFromChannels(internal)
				Expect(builtins).ToNot(BeEmpty())
				builtin := builtins[0]
				tsk := createTask(ctx, builtin)
				DeferCleanup(func(ctx SpecContext) {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return layer.Task.NewWriter(tx).Delete(ctx, tsk.Key, false)
					})).To(Succeed())
				})
				want := deleteManyErr(ctx, builtin)
				Expect(want).To(MatchError(ContainSubstring("can't delete built-in")))
				Expect(apply(ctx, nil, builtin)).Error().To(MatchError(want.Error()))
			})

		It("Should leave a task picked for delete in place when Apply through the DB "+
			"fails on a built-in channel", func(ctx SpecContext) {
			var internal []channel.Channel
			Expect(layer.Channel.NewRetrieve().
				Where(channel.MatchBuiltin(true)).
				Entries(&internal).
				Exec(ctx, db)).To(Succeed())
			builtin := channel.KeysFromChannels(internal)[0]
			tsk := createTask(ctx, builtin)
			DeferCleanup(func(ctx SpecContext) {
				if taskExists(ctx, tsk.Key) {
					Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
						return layer.Task.NewWriter(tx).Delete(ctx, tsk.Key, false)
					})).To(Succeed())
				}
			})
			id := task.ResourceID(tsk.Key).String()
			Expect(apply(
				ctx,
				map[string]impact.Effect{id: impact.EffectDelete},
				builtin,
			)).Error().To(MatchError(ContainSubstring("can't delete built-in channel")))
			Expect(exists(ctx, builtin)).To(BeTrue())
			Expect(taskExists(ctx, tsk.Key)).To(BeTrue())
		})
	})

	Describe("Restrict error", func() {
		It("Should name the target that DeleteMany names for one task that holds "+
			"two deleted channels", func(ctx SpecContext) {
			a := createChannel(ctx, channel.Channel{})
			b := createChannel(ctx, channel.Channel{})
			createTask(ctx, a.Key(), b.Key())
			want := deleteManyErr(ctx, b.Key(), a.Key())
			Expect(want).To(MatchError(ContainSubstring("cannot delete channel")))
			Expect(apply(ctx, nil, b.Key(), a.Key())).Error().
				To(MatchError(want.Error()))
		})

		It("Should name the holder that DeleteMany names for two tasks of two types",
			func(ctx SpecContext) {
				ch := createChannel(ctx, channel.Channel{})
				createModbusTask(
					ctx,
					"modbus_read",
					keyWithPrefix("ffffffff-ffff-4fff-bfff"),
					ch.Key(),
				)
				createModbusTask(
					ctx,
					"modbus_write",
					keyWithPrefix("00000000-0000-4000-8000"),
					ch.Key(),
				)
				want := deleteManyErr(ctx, ch.Key())
				Expect(want).To(MatchError(ContainSubstring("cannot delete channel")))
				Expect(apply(ctx, nil, ch.Key())).Error().To(MatchError(want.Error()))
			})
	})

	Describe("Drop", func() {
		// entryKeysOf returns the key of each channel entry of the task with k.
		entryKeysOf := func(ctx SpecContext, k task.Key) []string {
			GinkgoHelper()
			var t task.Task
			Expect(layer.Task.NewRetrieve().
				Where(task.MatchKeys(k)).
				Entry(&t).
				Exec(ctx, db)).To(Succeed())
			entries, ok := t.Config["channels"].([]any)
			Expect(ok).To(BeTrue())
			keys := make([]string, len(entries))
			for i, e := range entries {
				fields, ok := e.(map[string]any)
				Expect(ok).To(BeTrue())
				keys[i], ok = fields["key"].(string)
				Expect(ok).To(BeTrue())
			}
			return keys
		}
		dropFrom := func(tsk task.Task) map[string]impact.Effect {
			return map[string]impact.Effect{
				task.ResourceID(tsk.Key).String(): impact.EffectDrop,
			}
		}

		It(
			"Should offer cancel, drop, and delete on a task that reads the channel",
			func(
				ctx SpecContext,
			) {
				ch := createChannel(ctx, channel.Channel{})
				tsk := createTask(ctx, ch.Key())
				p := MustSucceed(layer.Impact.Plan(
					ctx,
					db,
					deleteOf(ch.Key()),
					impact.PlanOptions{},
				))
				Expect(p.Entries).To(ContainElement(SatisfyAll(
					HaveField("Record", task.ResourceID(tsk.Key)),
					HaveField("Choices", Equal([]impact.Effect{
						impact.EffectCancel,
						impact.EffectDrop,
						impact.EffectDelete,
					})),
				)))
			},
		)

		It("Should remove the entry of each deleted channel and keep the task", func(
			ctx SpecContext,
		) {
			a := createChannel(ctx, channel.Channel{})
			b := createChannel(ctx, channel.Channel{})
			kept := createChannel(ctx, channel.Channel{})
			tsk := createTask(ctx, a.Key(), b.Key(), kept.Key())
			MustSucceed(apply(ctx, dropFrom(tsk), a.Key(), b.Key()))
			Expect(exists(ctx, a.Key())).To(BeFalse())
			Expect(exists(ctx, b.Key())).To(BeFalse())
			Expect(taskExists(ctx, tsk.Key)).To(BeTrue())
			Expect(entryKeysOf(ctx, tsk.Key)).To(Equal([]string{"coil-2"}))
		})

		It("Should keep a task that loses its only channel", func(ctx SpecContext) {
			ch := createChannel(ctx, channel.Channel{})
			tsk := createTask(ctx, ch.Key())
			MustSucceed(apply(ctx, dropFrom(tsk), ch.Key()))
			Expect(exists(ctx, ch.Key())).To(BeFalse())
			Expect(taskExists(ctx, tsk.Key)).To(BeTrue())
			Expect(entryKeysOf(ctx, tsk.Key)).To(BeEmpty())
		})

		It("Should stop a task that a pick drops from", func(ctx SpecContext) {
			ch := createChannel(ctx, channel.Channel{})
			tsk := createTask(ctx, ch.Key())
			Expect(
				layer.Impact.Stopping(ctx, db, deleteOf(ch.Key()), impact.ApplyOptions{
					Picks: picksOf(dropFrom(tsk)),
				}),
			).To(Equal([]resource.ID{task.ResourceID(tsk.Key)}))
		})
	})
})
