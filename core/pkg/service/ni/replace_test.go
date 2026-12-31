// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ni_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/move"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Replace", func() {
	var (
		db   *gorp.DB
		svc  *service.Layer
		old  device.Device
		chs  []channel.Channel
		read task.Task
	)
	create := func(ctx SpecContext, d device.Device) device.Device {
		GinkgoHelper()
		d.Rack = svc.Rack.EmbeddedKey
		d.Name = uuid.New().String()
		d.Serial = new(uuid.New().String())
		d.ResourceName = uuid.New().String()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NI.Devices.NewWriter(tx).Create(ctx, &d)
		})).To(Succeed())
		return d
	}
	replace := func(
		ctx SpecContext, replacement device.Key, fit move.Refit,
	) (res move.Refitted, err error) {
		err = db.WithTx(ctx, func(tx gorp.Tx) error {
			res, err = svc.NI.Replace(
				ctx, tx, svc.TaskMove.NewWriter(tx, nil), old.Key, replacement, fit,
			)
			return err
		})
		return res, err
	}
	retrieve := func(ctx SpecContext, key device.Key) (d device.Device, err error) {
		err = svc.NI.Devices.NewRetrieve().
			Where(device.MatchKeys(key)).
			Entry(&d).
			Exec(ctx, db)
		return d, err
	}
	BeforeEach(func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		db = node.DB
		svc = MustOpenContext(layer.Open(ctx, node))
		old = create(ctx, device.Device{Model: "PXI-6255"})
		chs = make([]channel.Channel, 2)
		for i := range chs {
			chs[i] = channel.Channel{
				Handle:     "c" + uuid.New().String()[:8],
				DataType: telem.Float32T,
				Virtual:  true,
			}
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := svc.Channel.NewWriter(tx).CreateMany(ctx, &chs); err != nil {
				return err
			}
			read = task.Task{
				Name: "Read", Type: "ni_analog_read",
				Config: msgpack.EncodedJSON{"channels": []any{
					map[string]any{
						"key": "a", "type": "ai_voltage", "port": 0,
						"channel": chs[0].Key(), "device": old.Key.String(),
					},
					map[string]any{
						"key": "b", "type": "ai_voltage", "port": 20,
						"channel": chs[1].Key(), "device": old.Key.String(),
					},
				}},
			}
			return svc.Task.NewWriter(tx).Create(ctx, &read)
		})).To(Succeed())
	})

	It("Should leave the tasks alone when the models are the same", func(
		ctx SpecContext,
	) {
		next := create(ctx, device.Device{Model: old.Model})
		Expect(replace(ctx, next.Key, move.Refit{})).To(BeZero())
		Expect(MustSucceed(retrieve(ctx, old.Key)).Serial).To(Equal(next.Serial))
		Expect(retrieve(ctx, next.Key)).Error().To(MatchError(query.ErrNotFound))
	})

	It("Should fit the tasks to another model", func(ctx SpecContext) {
		next := create(ctx, device.Device{
			Model: "PXIe-6341",
			Hardware: &device.Hardware{
				AnalogInputs: []device.AnalogInputPort{{Port: 0}, {Port: 2}},
			},
		})
		res := MustSucceed(replace(ctx, next.Key, move.Refit{
			Disable: channel.Keys{chs[1].Key()},
		}))
		Expect(res.Unfit).To(HaveExactElements(SatisfyAll(
			HaveField("Channels", channel.Keys{chs[1].Key()}),
			HaveField("Address", "ai20"),
		)))
		got := MustSucceed(retrieve(ctx, old.Key))
		Expect(got.Name).To(Equal(old.Name))
		Expect(got.Model).To(Equal(next.Model))
	})

	It("Should change nothing while a channel does not fit", func(ctx SpecContext) {
		next := create(ctx, device.Device{
			Model: "PXIe-6341",
			Hardware: &device.Hardware{
				AnalogInputs: []device.AnalogInputPort{{Port: 0}, {Port: 2}},
			},
		})
		Expect(replace(ctx, next.Key, move.Refit{})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("the device has no port ai20")),
		))
		Expect(MustSucceed(retrieve(ctx, old.Key)).Model).To(Equal(old.Model))
	})

	It("Should refuse another model whose ports no scan has read", func(
		ctx SpecContext,
	) {
		next := create(ctx, device.Device{Model: "PXIe-6341"})
		Expect(replace(ctx, next.Key, move.Refit{
			Disable: channel.Keys{chs[1].Key()},
		})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("the ports of the device are not known yet")),
		))
		Expect(MustSucceed(retrieve(ctx, old.Key)).Model).To(Equal(old.Model))
		Expect(retrieve(ctx, next.Key)).To(HaveField("Name", next.Name))
	})

	It("Should fail when the replacement does not exist", func(ctx SpecContext) {
		Expect(replace(ctx, uuid.New(), move.Refit{})).Error().
			To(MatchError(query.ErrNotFound))
	})
})
