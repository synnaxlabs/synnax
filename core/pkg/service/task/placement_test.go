// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package task_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/labjack"
	labjackdevice "github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/ni"
	nidevice "github.com/synnaxlabs/synnax/pkg/service/ni/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Placement", func() {
	var (
		db      *gorp.DB
		svc     *task.Service
		racks   *rack.Service
		devices *device.Service
		niSvc   *ni.Service
		lj      *labjack.Service
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
		stat := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		roles := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: db}))
		racks = MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:         db,
			HostKey:    1,
			Status:     stat,
			DriverRole: MustSucceed(racktestutil.CreateDriverRole(ctx, db, roles)),
		}))
		devices = MustOpen(device.OpenService(ctx, device.ServiceConfig{
			DB:     db,
			Status: stat,
			Rack:   racks,
		}))
		lj = MustOpen(labjack.OpenService(ctx, labjack.ServiceConfig{
			DB:     db,
			Status: stat,
		}))
		niSvc = MustOpen(ni.OpenService(ctx, ni.ServiceConfig{DB: db, Status: stat}))
		svc = MustOpen(task.OpenService(ctx, task.ServiceConfig{
			DB:     db,
			Rack:   racks,
			Status: stat,
			ImEx:   imex.NewService(),
			Configs: MustSucceed(
				config.NewRegistry(append(lj.Stores(), niSvc.Stores()...)...),
			),
			RackOf: rack.Of,
		}))
	})
	createRack := func(ctx SpecContext, name string) rack.Key {
		GinkgoHelper()
		r := rack.Rack{Name: name}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return racks.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
		return r.Key
	}
	createDevice := func(ctx SpecContext, key string, r rack.Key) {
		GinkgoHelper()
		d := device.Device{
			Key:      key,
			Rack:     r,
			Name:     key,
			Make:     "LabJack",
			Model:    "LJM_dtT7",
			Location: "USB",
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return devices.NewWriter(tx).Create(ctx, &d)
		})).To(Succeed())
	}
	createNIDevice := func(ctx SpecContext, r rack.Key) nidevice.Key {
		GinkgoHelper()
		d := nidevice.Device{
			Rack:         r,
			Name:         "PXI-6255",
			ResourceName: uuid.New().String(),
			Model:        "PXI-6255",
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return niSvc.Devices.NewWriter(tx).Create(ctx, &d)
		})).To(Succeed())
		return d.Key
	}
	createLabJack := func(ctx SpecContext, serial uint32, r rack.Key) string {
		GinkgoHelper()
		d := labjackdevice.Device{
			Rack:       r,
			Name:       "T7",
			Serial:     serial,
			Connection: labjackdevice.ConnectionUSB,
			Model:      labjackdevice.ModelT7,
			Ports:      labjackdevice.Ports{Variant: labjackdevice.T7Ports{}},
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return lj.Devices.NewWriter(tx).Create(ctx, &d)
		})).To(Succeed())
		return d.Key.String()
	}
	createTask := func(ctx SpecContext, r rack.Key, dev string) (task.Task, error) {
		cfg := msgpack.EncodedJSON{"state_rate": 10}
		if dev != "" {
			cfg["device"] = dev
		}
		t := task.Task{
			Type:   "labjack_write",
			Rack:   r,
			Name:   "LabJack Write",
			Config: cfg,
		}
		if err := db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &t)
		}); err != nil {
			return task.Task{}, err
		}
		return t, nil
	}

	channels := func(devs ...nidevice.Key) []any {
		chs := make([]any, len(devs))
		for i, d := range devs {
			chs[i] = map[string]any{"type": "ai_voltage", "device": d, "port": i}
		}
		return chs
	}
	createAnalogRead := func(
		ctx SpecContext,
		r rack.Key,
		devs ...nidevice.Key,
	) (task.Task, error) {
		t := task.Task{
			Type: "ni_analog_read",
			Rack: r,
			Name: "NI Analog Read",
			Config: msgpack.EncodedJSON{
				"sample_rate": 10,
				"channels":    channels(devs...),
			},
		}
		if err := db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &t)
		}); err != nil {
			return task.Task{}, err
		}
		return t, nil
	}
	apply := func(ctx SpecContext, key task.Key, path []string, value any) (
		added []task.Action,
		err error,
	) {
		err = db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			added, err = svc.NewWriter(tx).Apply(
				ctx,
				key,
				task.NewSetAction(task.SetPayload{Path: path, Value: value}),
			)
			return err
		})
		return added, err
	}
	retrieve := func(ctx SpecContext, key task.Key) task.Task {
		GinkgoHelper()
		var t task.Task
		Expect(svc.NewRetrieve().
			Where(task.MatchKeys(key)).
			Entry(&t).
			Exec(ctx, db)).To(Succeed())
		return t
	}

	It("Should put a created task on the rack of its device", func(ctx SpecContext) {
		devRack := createRack(ctx, "Device Rack")
		dev := createLabJack(ctx, 470010001, devRack)
		t := MustSucceed(createTask(ctx, createRack(ctx, "Other Rack"), dev))
		Expect(t.Rack).To(Equal(devRack))
		Expect(retrieve(ctx, t.Key).Rack).To(Equal(devRack))
	})

	It("Should move a task to the rack of the device that an edit names",
		func(ctx SpecContext) {
			first, second := createRack(ctx, "First"), createRack(ctx, "Second")
			a := createLabJack(ctx, 470010001, first)
			b := createLabJack(ctx, 470010002, second)
			t := MustSucceed(createTask(ctx, first, a))
			added := MustSucceed(apply(ctx, t.Key, []string{"config", "device"}, b))
			Expect(retrieve(ctx, t.Key).Rack).To(Equal(second))
			Expect(added).To(ContainElement(task.NewSetAction(task.SetPayload{
				Path:  []string{"rack"},
				Value: second,
			})))
		},
	)

	It("Should add no rack set when an edit keeps the task on its rack",
		func(ctx SpecContext) {
			r := createRack(ctx, "Rack")
			a := createLabJack(ctx, 470010001, r)
			b := createLabJack(ctx, 470010002, r)
			t := MustSucceed(createTask(ctx, r, a))
			added := MustSucceed(apply(ctx, t.Key, []string{"config", "device"}, b))
			Expect(added).ToNot(ContainElement(task.NewSetAction(task.SetPayload{
				Path:  []string{"rack"},
				Value: r,
			})))
			Expect(retrieve(ctx, t.Key).Rack).To(Equal(r))
		},
	)

	It("Should refuse to create a task whose devices are on different racks",
		func(ctx SpecContext) {
			a := createNIDevice(ctx, createRack(ctx, "First"))
			b := createNIDevice(ctx, createRack(ctx, "Second"))
			other := createRack(ctx, "Other")
			Expect(createAnalogRead(ctx, other, a, b)).
				Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("must be on one rack")),
			))
		},
	)

	It("Should refuse an edit that puts the devices on different racks",
		func(ctx SpecContext) {
			first := createRack(ctx, "First")
			a := createNIDevice(ctx, first)
			b := createNIDevice(ctx, createRack(ctx, "Second"))
			t := MustSucceed(createAnalogRead(ctx, first, a))
			Expect(apply(
				ctx,
				t.Key,
				[]string{"config", "channels"},
				channels(a, b),
			)).Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("must be on one rack")),
			))
			Expect(retrieve(ctx, t.Key).Rack).To(Equal(first))
		},
	)

	It("Should keep a task that names no device on its rack", func(ctx SpecContext) {
		r := createRack(ctx, "Own Rack")
		t := MustSucceed(createTask(ctx, r, ""))
		Expect(t.Rack).To(Equal(r))
	})
})
