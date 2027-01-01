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
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	modbustestutil "github.com/synnaxlabs/synnax/pkg/service/modbus/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/sift"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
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
				"would send the numbers of the new unit: Valve Write."),
		Entry("Should tell both",
			service.UnitTasksError{
				Running: []resource.ID{a}, Outputs: []resource.ID{b},
			},
			"Stop each running task that writes the channel, change the unit, and "+
				"start it again: PT Read. Remove the channel from each task that sends "+
				"it out, since the task would send the numbers of the new unit: "+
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
	// createModbus creates a Modbus task of typ on the channel with key.
	createModbus := func(
		ctx context.Context,
		typ string,
		key channel.Key,
	) resource.ID {
		GinkgoHelper()
		dev := modbustestutil.NewServer(l.Rack.EmbeddedKey)
		t := task.Task{
			Name: typ,
			Type: typ,
			Config: msgpack.EncodedJSON{
				"device": dev.Key,
				"channels": []any{map[string]any{
					"type": "coil", "key": "coil", "address": 0, "channel": key,
				}},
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
