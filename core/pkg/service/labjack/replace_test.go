// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package labjack_test

import (
	"math/rand/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/device"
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
		d.Serial = rand.Uint32()
		d.Connection = device.ConnectionUSB
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.LabJack.Devices.NewWriter(tx).Create(ctx, &d)
		})).To(Succeed())
		return d
	}
	replace := func(
		ctx SpecContext, replacement device.Key, fit move.Refit,
	) (res move.Refitted, err error) {
		err = db.WithTx(ctx, func(tx gorp.Tx) error {
			res, err = svc.LabJack.Replace(
				ctx, tx, svc.TaskMove.NewWriter(tx, nil), old.Key, replacement, fit,
			)
			return err
		})
		return res, err
	}
	retrieve := func(ctx SpecContext, key device.Key) (d device.Device, err error) {
		err = svc.LabJack.Devices.NewRetrieve().
			Where(device.MatchKeys(key)).
			Entry(&d).
			Exec(ctx, db)
		return d, err
	}
	BeforeEach(func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		db = node.DB
		svc = MustOpenContext(layer.Open(ctx, node))
		old = create(ctx, device.Device{Model: device.ModelT7})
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
				Name: "Read", Type: "labjack_read",
				Config: msgpack.EncodedJSON{
					"device": old.Key.String(),
					"channels": []any{
						map[string]any{
							"key": "a", "type": "analog", "port": "AIN0",
							"channel": chs[0].Key(),
						},
						map[string]any{
							"key": "b", "type": "analog", "port": "AIN12",
							"channel": chs[1].Key(),
						},
					},
				},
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
		next := create(ctx, device.Device{Model: device.ModelT4})
		res := MustSucceed(replace(ctx, next.Key, move.Refit{
			Disable: channel.Keys{chs[1].Key()},
		}))
		Expect(res.Unfit).To(HaveExactElements(SatisfyAll(
			HaveField("Channels", channel.Keys{chs[1].Key()}),
			HaveField("Address", "AIN12"),
		)))
		got := MustSucceed(retrieve(ctx, old.Key))
		Expect(got.Name).To(Equal(old.Name))
		Expect(got.Model).To(Equal(next.Model))
	})

	It("Should change nothing while a channel does not fit", func(ctx SpecContext) {
		next := create(ctx, device.Device{Model: device.ModelT4})
		Expect(replace(ctx, next.Key, move.Refit{})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("a T4 has no port AIN12")),
		))
		Expect(MustSucceed(retrieve(ctx, old.Key)).Model).To(Equal(old.Model))
	})

	It("Should fail when the replacement does not exist", func(ctx SpecContext) {
		Expect(replace(ctx, uuid.New(), move.Refit{})).Error().
			To(MatchError(query.ErrNotFound))
	})
})
