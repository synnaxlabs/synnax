// Copyright 2027 Synnax Labs, Inc.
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
	"maps"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	labjackdevice "github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	modbustestutil "github.com/synnaxlabs/synnax/pkg/service/modbus/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	scaletestutil "github.com/synnaxlabs/synnax/pkg/service/scale/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/sift"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("UnitTasksError", func() {
	a, b := task.ResourceID(uuid.New()), task.ResourceID(uuid.New())
	names := map[resource.ID]string{a: "PT Read", b: "Valve Write"}
	name := func(id resource.ID) string { return names[id] }

	DescribeTable("Describe",
		func(err service.UnitTasksError, expected string) {
			Expect(err.Describe(name)).To(Equal(expected))
		},
		Entry("Should tell a person to stop the tasks that write the channel",
			service.UnitTasksError{Running: []resource.ID{a, b}},
			"Stop each running task that writes the channel, change the unit, and "+
				"start it again: PT Read, Valve Write."),
		Entry("Should tell a person to take the channel out of output tasks",
			service.UnitTasksError{Outputs: []resource.ID{b}},
			"Remove the channel from each task that sends it out, since the task "+
				"cannot use the new unit: Valve Write."),
		Entry(
			"Should tell a person where a task takes the unit from",
			service.UnitTasksError{Sources: []resource.ID{a}},
			"Change the unit in the scale or the input of each task that sets it, then "+
				"deploy the task: PT Read.",
		),
		Entry("Should tell both",
			service.UnitTasksError{
				Running: []resource.ID{a}, Outputs: []resource.ID{b},
			},
			"Stop each running task that writes the channel, change the unit, and "+
				"start it again: PT Read. Remove the channel from each task that sends "+
				"it out, since the task cannot use the new unit: "+
				"Valve Write."),
	)

	It("Should be a validation error that names the key of each task", func() {
		Expect(service.UnitTasksError{Running: []resource.ID{a}}).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(a.String())),
		))
	})
})

var _ = Describe("Units and tasks", func() {
	var (
		node testutil.Node
		l    *service.Layer
	)
	BeforeEach(func(ctx SpecContext) {
		node = testutil.NewNode(ctx)
		l = MustOpenContext(layer.Open(ctx, node))
	})
	inTx := func(ctx context.Context, f func(tx gorp.Tx) error) {
		GinkgoHelper()
		Expect(node.DB.WithTx(ctx, f)).To(Succeed())
	}
	create := func(ctx context.Context, virtual bool) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name: UniqueChannelName(), DataType: telem.Float64T, Virtual: virtual,
		}
		Create(ctx, node.DB, l.Channel, &ch)
		return ch
	}
	// createModbus creates a Modbus task of typ on the channel with key. Its entry is a
	// coil with the fields of more.
	createModbus := func(
		ctx context.Context,
		typ string,
		key channel.Key,
		more ...map[string]any,
	) resource.ID {
		GinkgoHelper()
		entry := map[string]any{
			"type": "coil", "key": "coil", "address": 0, "channel": key,
		}
		for _, m := range more {
			maps.Copy(entry, m)
		}
		dev := modbustestutil.NewServer(l.Rack.EmbeddedKey)
		t := task.Task{
			Name: typ + "_" + key.String() + "_" + dev.Key.String(),
			Type: typ,
			Config: msgpack.EncodedJSON{
				"device": dev.Key, "channels": []any{entry},
			},
		}
		inTx(ctx, func(tx gorp.Tx) error {
			if err := l.Modbus.Servers.NewWriter(tx).Create(ctx, &dev); err != nil {
				return err
			}
			return l.Task.NewWriter(tx).Create(ctx, &t)
		})
		return t.ResourceID()
	}
	setRunning := func(ctx context.Context, id resource.ID, running bool) {
		GinkgoHelper()
		stat := task.Status{
			Owner:   &id,
			Variant: status.VariantSuccess,
			Message: "Task status",
			Time:    telem.Now(),
			Details: task.StatusDetails{Running: running},
		}
		inTx(ctx, func(tx gorp.Tx) error {
			return l.Status.NewWriter(tx).Set(ctx, &stat)
		})
	}
	apply := func(ctx context.Context, key channel.Key, acts ...channel.Action) error {
		return node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := l.Channel.NewWriter(tx).Apply(ctx, key, acts...)
			return err
		})
	}
	set := func(text string) channel.Action {
		return channel.NewSetUnitAction(channel.SetUnitPayload{Unit: text})
	}
	label := func(text string) channel.Action {
		return channel.NewLabelUnitAction(
			channel.LabelUnitPayload{Key: channel.UnlabeledUnit, Unit: text},
		)
	}
	// unit returns the text of the unit of the channel with key.
	unit := func(ctx context.Context, key channel.Key) string {
		GinkgoHelper()
		return MustSucceed(l.Channel.UnitTexts(ctx, node.DB, key))[key]
	}
	stored := func(ctx context.Context, key channel.Key) (ch channel.Channel) {
		GinkgoHelper()
		Expect(l.Channel.NewRetrieve().
			Where(channel.MatchKeys(key)).
			Entry(&ch).
			Exec(ctx, node.DB)).To(Succeed())
		return ch
	}
	// refusal returns the tasks that refuse to give the channel with key the unit bar.
	refusal := func(ctx context.Context, key channel.Key) service.UnitTasksError {
		GinkgoHelper()
		err := apply(ctx, key, set("bar"))
		path := MustBeOK(errors.AsType[validate.PathError](err))
		Expect(path.Path).To(Equal([]string{"unit"}))
		return MustBeOK(errors.AsType[service.UnitTasksError](err))
	}

	It("Should refuse another unit while a task writes the channel", func(
		ctx SpecContext,
	) {
		key := create(ctx, false).Key()
		reads := createModbus(ctx, "modbus_read", key)
		setRunning(ctx, reads, true)
		By("Giving the channel its first unit")
		Expect(refusal(ctx, key).Running).To(Equal([]resource.ID{reads}))
		By("Labeling the samples that it has")
		Expect(apply(ctx, key, label("psi"))).To(Succeed())
		By("Giving the channel another unit")
		Expect(refusal(ctx, key).Running).To(Equal([]resource.ID{reads}))
		Expect(unit(ctx, key)).To(Equal("psi"))
		By("Stopping the task")
		setRunning(ctx, reads, false)
		Expect(apply(ctx, key, set("bar"))).To(Succeed())
		Expect(unit(ctx, key)).To(Equal("bar"))
	})

	It("Should take the unit off a channel while a task writes it", func(
		ctx SpecContext,
	) {
		key := create(ctx, false).Key()
		Expect(apply(ctx, key, label("psi"))).To(Succeed())
		setRunning(ctx, createModbus(ctx, "modbus_read", key), true)
		Expect(apply(ctx, key, set(""))).To(Succeed())
		Expect(stored(ctx, key).UnitText()).To(BeEmpty())
	})

	It("Should give a virtual channel another unit while a task writes it", func(
		ctx SpecContext,
	) {
		key := create(ctx, true).Key()
		setRunning(ctx, createModbus(ctx, "modbus_read", key), true)
		Expect(apply(ctx, key, set("psi"))).To(Succeed())
		Expect(apply(ctx, key, set("bar"))).To(Succeed())
		Expect(unit(ctx, key)).To(Equal("bar"))
	})

	DescribeTable("Should refuse to change the unit under a task that sends it out",
		func(ctx SpecContext, virtual, running bool) {
			key := create(ctx, virtual).Key()
			writes := createModbus(ctx, "modbus_write", key)
			setRunning(ctx, writes, running)
			By("Giving the channel its first unit")
			Expect(apply(ctx, key, set("psi"))).To(Succeed())
			By("Giving the channel another unit")
			Expect(refusal(ctx, key)).To(Equal(
				service.UnitTasksError{Outputs: []resource.ID{writes}},
			))
			Expect(unit(ctx, key)).To(Equal("psi"))
			By("Correcting the label")
			Expect(apply(ctx, key, channel.NewLabelUnitAction(channel.LabelUnitPayload{
				Key: stored(ctx, key).Unit, Unit: "bar",
			}))).To(Succeed())
			Expect(unit(ctx, key)).To(Equal("bar"))
		},
		Entry("that runs", true, true),
		Entry("that is stopped", true, false),
		Entry("on a stored channel", false, true),
	)

	It("Should refuse a first unit and another one in one change", func(
		ctx SpecContext,
	) {
		key := create(ctx, true).Key()
		createModbus(ctx, "modbus_write", key)
		Expect(
			apply(ctx, key, label("psi"), set("bar")),
		).To(MatchError(ContainSubstring(
			"Remove the channel from each task that sends it out",
		)))
		Expect(unit(ctx, key)).To(BeEmpty())
	})

	It("Should name each task in one error", func(ctx SpecContext) {
		key := create(ctx, false).Key()
		Expect(apply(ctx, key, set("psi"))).To(Succeed())
		reads := createModbus(ctx, "modbus_read", key)
		writes := createModbus(ctx, "modbus_write", key)
		setRunning(ctx, reads, true)
		Expect(refusal(ctx, key)).To(Equal(service.UnitTasksError{
			Running: []resource.ID{reads}, Outputs: []resource.ID{writes},
		}))
	})

	// createOutput creates an output that takes psi from the channel with key.
	createOutput := func(ctx context.Context, key channel.Key) resource.ID {
		GinkgoHelper()
		pressure := MustSucceed(scaletestutil.Create(ctx, node.DB, l.Scale, "V"))
		Expect(scaletestutil.Set(
			ctx, node.DB, l.Scale, pressure, "psi", "scaled_unit",
		)).To(Succeed())
		dev := labjackdevice.Device{
			Rack:       l.Rack.EmbeddedKey,
			Name:       "T7 " + key.String(),
			Serial:     uint32(key),
			Connection: labjackdevice.ConnectionUSB,
			Model:      labjackdevice.ModelT7,
			Identifier: "t7_" + key.String(),
		}
		output := task.Task{
			Name: "output_" + key.String(),
			Type: "labjack_write",
		}
		inTx(ctx, func(tx gorp.Tx) error {
			if err := l.LabJack.Devices.NewWriter(tx).Create(ctx, &dev); err != nil {
				return err
			}
			output.Config = msgpack.EncodedJSON{
				"device": dev.Key,
				"channels": []any{map[string]any{
					"type": "analog", "key": "a", "port": "DAC0",
					"cmd_channel": key, "scale": pressure,
				}},
			}
			return l.Task.NewWriter(tx).Create(ctx, &output)
		})
		return output.ResourceID()
	}

	It("Should change the unit under an output that states one", func(
		ctx SpecContext,
	) {
		sent := create(ctx, true)
		writes := createOutput(ctx, sent.Key())
		Expect(apply(ctx, sent.Key(), set("psi"))).To(Succeed())
		setRunning(ctx, writes, true)
		Expect(apply(ctx, sent.Key(), set("bar"))).To(Succeed())
		By("Giving the output commands that it cannot convert")
		err := apply(ctx, sent.Key(), set("V"))
		Expect(MustBeOK(errors.AsType[service.UnitTasksError](err))).To(Equal(
			service.UnitTasksError{Outputs: []resource.ID{writes}},
		))
		Expect(unit(ctx, sent.Key())).To(Equal("bar"))
	})

	It("Should refuse a label that an output cannot convert", func(ctx SpecContext) {
		key := create(ctx, true).Key()
		refused := service.UnitTasksError{
			Outputs: []resource.ID{createOutput(ctx, key)},
		}
		By("Giving the channel its first unit")
		err := apply(ctx, key, set("V"))
		Expect(MustBeOK(errors.AsType[service.UnitTasksError](err))).To(Equal(refused))
		Expect(unit(ctx, key)).To(BeEmpty())
		Expect(apply(ctx, key, set("bar"))).To(Succeed())
		By("Correcting the label")
		relabel := func(text string) error {
			return apply(ctx, key, channel.NewLabelUnitAction(channel.LabelUnitPayload{
				Key: stored(ctx, key).Unit, Unit: text,
			}))
		}
		err = relabel("turns")
		Expect(MustBeOK(errors.AsType[service.UnitTasksError](err))).To(Equal(refused))
		Expect(unit(ctx, key)).To(Equal("bar"))
		Expect(relabel("kPa")).To(Succeed())
		By("Taking the label off")
		Expect(relabel("")).To(Succeed())
	})

	DescribeTable("Should keep a channel in the unit that a task sets",
		func(ctx SpecContext, virtual bool) {
			key := create(ctx, virtual).Key()
			pressure := MustSucceed(scaletestutil.Create(ctx, node.DB, l.Scale, "V"))
			state := func(unit string) {
				GinkgoHelper()
				Expect(scaletestutil.Set(
					ctx, node.DB, l.Scale, pressure, unit, "scaled_unit",
				)).To(Succeed())
			}
			state("psi")
			reads := createModbus(ctx, "modbus_read", key, map[string]any{
				"type": "holding_register", "data_type": "float32", "scale": pressure,
			})
			refuses := func(acts ...channel.Action) {
				GinkgoHelper()
				before := unit(ctx, key)
				err := apply(ctx, key, acts...)
				Expect(MustBeOK(errors.AsType[service.UnitTasksError](err))).To(Equal(
					service.UnitTasksError{Sources: []resource.ID{reads}},
				))
				Expect(unit(ctx, key)).To(Equal(before))
			}
			refuses(set("bar"))
			refuses(label("bar"))
			Expect(apply(ctx, key, set("psi"))).To(Succeed())
			refuses(set("bar"))
			refuses(set(""))
			By("Giving the unit that the task states, while it runs")
			setRunning(ctx, reads, true)
			state("bar")
			Expect(apply(ctx, key, set("bar"))).To(Succeed())
			By("Correcting the unit of older samples")
			first := stored(ctx, key).Units
			Expect(first).To(HaveLen(2))
			old := MustBeOK(lo.FindKey(first, "psi"))
			Expect(apply(ctx, key, channel.NewLabelUnitAction(
				channel.LabelUnitPayload{Key: old, Unit: "kPa"},
			))).To(Succeed())
			By("Correcting the unit to the one that the task states")
			state("kPa")
			Expect(apply(ctx, key, channel.NewLabelUnitAction(
				channel.LabelUnitPayload{Key: stored(ctx, key).Unit, Unit: "kPa"},
			))).To(Succeed())
			Expect(unit(ctx, key)).To(Equal("kPa"))
			By("Dropping the unit from the scale")
			state("")
			Expect(apply(ctx, key, set(""))).To(Succeed())
		},
		Entry("Should keep a stored channel", false),
		Entry("Should keep a virtual channel", true),
	)

	// deploy creates and deploys a task whose scale gives the channel with key unit.
	deploy := func(ctx context.Context, key channel.Key, unit string) {
		GinkgoHelper()
		scaled := MustSucceed(scaletestutil.Create(ctx, node.DB, l.Scale, "V"))
		Expect(scaletestutil.Set(
			ctx, node.DB, l.Scale, scaled, unit, "scaled_unit",
		)).To(Succeed())
		id := createModbus(ctx, "modbus_read", key, map[string]any{
			"type": "holding_register", "data_type": "float32", "scale": scaled,
		})
		inTx(ctx, func(tx gorp.Tx) error {
			_, err := l.TaskProvision.NewWriter(tx).Apply(ctx, uuid.MustParse(id.Key))
			return err
		})
	}

	It("Should let the last deploy decide between two tasks", func(ctx SpecContext) {
		key := create(ctx, false).Key()
		deploy(ctx, key, "psi")
		deploy(ctx, key, "bar")
		Expect(unit(ctx, key)).To(Equal("bar"))
	})

	It("Should keep an open writer in its unit when a deploy sets another one", func(
		ctx SpecContext,
	) {
		key := create(ctx, false).Key()
		Expect(apply(ctx, key, set("bar"))).To(Succeed())
		w := MustSucceed(l.Framer.OpenWriter(ctx, framer.WriterConfig{
			ControlSubject: control.Subject{Name: "script"},
			Keys:           channel.Keys{key},
			Start:          telem.SecondTS,
		}))
		write := func(second telem.TimeStamp) {
			GinkgoHelper()
			Expect(w.Write(frame.NewMulti(
				channel.Keys{w.Clocks()[key], key},
				[]telem.Series{
					telem.NewSeriesSecondsTSV(second), telem.NewSeriesV(2.0),
				},
			))).To(BeTrue())
		}
		write(1)
		deploy(ctx, key, "kPa")
		Expect(unit(ctx, key)).To(Equal("kPa"))
		write(2)
		Expect(w.Close()).To(Succeed())
		iter := MustSucceed(l.Framer.OpenIterator(ctx, framer.IteratorConfig{
			Keys: channel.Keys{key}, Bounds: telem.TimeRangeMax,
		}))
		var values []float64
		for ok := iter.SeekFirst(); ok && iter.Next(telem.TimeSpanMax); {
			for _, series := range iter.Value().Get(key).Series {
				values = append(values, series.Unmarshal[float64]()...)
			}
		}
		Expect(iter.Close()).To(Succeed())
		Expect(values).To(HaveExactElements(200.0, 200.0))
	})

	It("Should refuse a deploy that gives the commands of an output a new unit", func(
		ctx SpecContext,
	) {
		key := create(ctx, false).Key()
		pressure := MustSucceed(scaletestutil.Create(ctx, node.DB, l.Scale, "V"))
		state := func(unit string) {
			GinkgoHelper()
			Expect(scaletestutil.Set(
				ctx, node.DB, l.Scale, pressure, unit, "scaled_unit",
			)).To(Succeed())
		}
		reads := createModbus(ctx, "modbus_read", key, map[string]any{
			"type": "holding_register", "data_type": "float32", "scale": pressure,
		})
		setRunning(ctx, reads, true)
		deploy := func() error {
			return node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := l.TaskProvision.NewWriter(tx).
					Apply(ctx, uuid.MustParse(reads.Key))
				return err
			})
		}
		state("psi")
		Expect(deploy()).To(Succeed())
		writes := createModbus(ctx, "modbus_write", key)
		state("bar")
		Expect(MustBeOK(errors.AsType[service.UnitTasksError](deploy()))).To(Equal(
			service.UnitTasksError{Outputs: []resource.ID{writes}},
		))
		Expect(unit(ctx, key)).To(Equal("psi"))
	})

	It("Should change the unit under a Sift stream", func(ctx SpecContext) {
		key := create(ctx, false).Key()
		Expect(apply(ctx, key, set("psi"))).To(Succeed())
		stream := task.Task{
			Name: "stream",
			Type: sift.StreamTaskType,
			Config: msgpack.EncodedJSON{
				"asset": "rig", "channels": []any{float64(key)},
			},
		}
		inTx(ctx, func(tx gorp.Tx) error {
			return l.Task.NewWriter(tx).Create(ctx, &stream)
		})
		setRunning(ctx, stream.ResourceID(), true)
		Expect(apply(ctx, key, set("bar"))).To(Succeed())
	})

	It("Should change the unit under an automation that runs", func(ctx SpecContext) {
		in, out := create(ctx, false), create(ctx, false)
		Expect(apply(ctx, in.Key(), set("psi"))).To(Succeed())
		Expect(apply(ctx, out.Key(), set("psi"))).To(Succeed())
		rck := MustSucceed(l.Rack.RetrieveOrCreateEmbedded(ctx, "units"))
		a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
			Name: "abort",
			Source: arc.Source{Variant: arc.TextSource{
				Text: text.Text{Raw: in.Handle + " -> " + out.Handle},
			}},
		}}}
		var tsk *task.Task
		inTx(ctx, func(tx gorp.Tx) (err error) {
			w := l.Arc.NewWriter(tx)
			if err = w.Create(ctx, &a); err != nil {
				return err
			}
			tsk, err = w.UpdateTask(ctx, a.Base().Key, arc.TaskUpdate{Rack: &rck.Key})
			return err
		})
		MustSucceed(l.Arc.DeployProgram(ctx, a.Base().Key, rck.Key))
		setRunning(ctx, tsk.ResourceID(), true)
		Expect(apply(ctx, in.Key(), set("bar"))).To(Succeed())
		Expect(apply(ctx, out.Key(), set("bar"))).To(Succeed())
	})
})
