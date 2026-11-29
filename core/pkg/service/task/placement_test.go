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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/labjack"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Placement", func() {
	var (
		db      *gorp.DB
		svc     *task.Service
		racks   *rack.Service
		devices *device.Service
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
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
		lj := MustOpen(labjack.OpenService(ctx, labjack.ServiceConfig{
			DB:     db,
			Status: stat,
		}))
		svc = MustOpen(task.OpenService(ctx, task.ServiceConfig{
			DB:      db,
			Rack:    racks,
			Status:  stat,
			ImEx:    imex.NewService(),
			Configs: MustSucceed(config.NewRegistry(lj.Stores()...)),
			RackOf:  devices.RackOf,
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
	createTask := func(ctx SpecContext, r rack.Key, dev string) (task.Task, error) {
		t := task.Task{
			Type:   "labjack_write",
			Rack:   r,
			Name:   "LabJack Write",
			Config: msgpack.EncodedJSON{"device": dev, "state_rate": 10},
		}
		return t, db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &t)
		})
	}

	It("Should put a created task on the rack of its device", func(ctx SpecContext) {
		devRack := createRack(ctx, "Device Rack")
		createDevice(ctx, "470010001", devRack)
		t := MustSucceed(createTask(ctx, createRack(ctx, "Other Rack"), "470010001"))
		Expect(t.Rack).To(Equal(devRack))
	})

	It("Should move a task to the rack of the device that an edit names",
		func(ctx SpecContext) {
			first, second := createRack(ctx, "First"), createRack(ctx, "Second")
			createDevice(ctx, "470010001", first)
			createDevice(ctx, "470010002", second)
			t := MustSucceed(createTask(ctx, first, "470010001"))
			var added []task.Action
			Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				added, err = svc.NewWriter(tx).Apply(
					ctx,
					t.Key,
					task.NewSetAction(task.SetPayload{
						Path:  []string{"config", "device"},
						Value: "470010002",
					}),
				)
				return err
			})).To(Succeed())
			var got task.Task
			Expect(svc.NewRetrieve().
				Where(task.MatchKeys(t.Key)).
				Entry(&got).
				Exec(ctx, db)).To(Succeed())
			Expect(got.Rack).To(Equal(second))
			Expect(added).To(ContainElement(task.NewSetAction(task.SetPayload{
				Path:  []string{"rack"},
				Value: second,
			})))
		},
	)

	It("Should keep a task that names no device on its rack", func(ctx SpecContext) {
		r := createRack(ctx, "Own Rack")
		t := MustSucceed(createTask(ctx, r, ""))
		Expect(t.Rack).To(Equal(r))
	})
})
