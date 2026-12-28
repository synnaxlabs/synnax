// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"context"
	"uuid"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/testutil"
)

// Devices holds the tasks on one kind of device, and the writes of such a device that
// DescribeDeviceEdits makes.
type Devices struct {
	// Services are the services that Stores use.
	Services Services
	// Stores store the configs of the tasks.
	Stores []config.Store
	// Create creates a device with the given key and a unique name on the given rack in
	// tx.
	Create func(ctx context.Context, tx gorp.Tx, key uuid.UUID, rack rack.Key) error
	// Set applies set to the device with the given key in tx.
	Set func(ctx context.Context, tx gorp.Tx, key uuid.UUID, set patch.Set) error
}

// deviceTasks are one task of each store, all on the same device.
type deviceTasks struct {
	Devices
	tasks  *tasktestutil.Tasks
	device uuid.UUID
	keys   []task.Key
}

// openDeviceTasks creates a device of devices and one task on it in each store.
func openDeviceTasks(ctx context.Context, devices Devices) deviceTasks {
	ginkgo.GinkgoHelper()
	t := deviceTasks{
		Devices: devices,
		tasks: testutil.MustOpen(tasktestutil.OpenTasks(
			ctx,
			tasktestutil.TasksConfig{
				DB:     devices.Services.DB,
				Status: devices.Services.Status,
				Rack:   devices.Services.Rack,
				Stores: devices.Stores,
			},
		)),
		device: uuid.New(),
		keys:   make([]task.Key, 0, len(devices.Stores)),
	}
	gomega.Expect(t.Services.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return t.Create(ctx, tx, t.device, t.Services.Rack.EmbeddedKey)
	})).To(gomega.Succeed())
	for _, store := range t.Stores {
		t.keys = append(t.keys, testutil.MustSucceed(
			t.tasks.Create(ctx, store, msgpack.EncodedJSON{"device": t.device}),
		))
	}
	return t
}

// edit applies set to the device.
func (t deviceTasks) edit(ctx context.Context, set patch.Set) {
	ginkgo.GinkgoHelper()
	gomega.Expect(t.Services.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return t.Set(ctx, tx, t.device, set)
	})).To(gomega.Succeed())
}

// hashes returns the stored config hash of each task, by the type of the task.
func (t deviceTasks) hashes(ctx context.Context) map[string]string {
	ginkgo.GinkgoHelper()
	var stored []task.Task
	gomega.Expect(t.tasks.NewRetrieve().
		Where(task.MatchKeys(t.keys...)).
		Entries(&stored).
		Exec(ctx, t.Services.DB)).To(gomega.Succeed())
	out := make(map[string]string, len(stored))
	for _, s := range stored {
		out[s.Type] = s.ConfigHash
	}
	return out
}

// expectChanged applies set to the device and expects it to change the config hash of
// each task.
func (t deviceTasks) expectChanged(ctx context.Context, set patch.Set) {
	ginkgo.GinkgoHelper()
	before := t.hashes(ctx)
	gomega.Expect(before).To(gomega.HaveLen(len(t.Stores)))
	t.edit(ctx, set)
	after := t.hashes(ctx)
	for typ, hash := range before {
		gomega.Expect(after).
			To(gomega.HaveKeyWithValue(typ, gomega.Not(gomega.Equal(hash))))
	}
}

// DescribeDeviceEdits describes what an edit to a device does to the config hash of the
// tasks on it. connection is an edit to how the Driver connects to the device that
// Devices.Create creates. open runs before each spec, after the suite setup.
func DescribeDeviceEdits(
	open func(ctx context.Context) Devices,
	connection patch.Set,
) bool {
	ginkgo.GinkgoHelper()
	return ginkgo.Describe("Device edits", func() {
		var tasks deviceTasks
		ginkgo.BeforeEach(func(ctx ginkgo.SpecContext) {
			tasks = openDeviceTasks(ctx, open(ctx))
		})

		ginkgo.It("Should change the config hash of each task on a device when the "+
			"connection of the device changes", func(ctx ginkgo.SpecContext) {
			tasks.expectChanged(ctx, connection)
		})

		ginkgo.It("Should change the config hash of each task on a device when the "+
			"device moves to another rack", func(ctx ginkgo.SpecContext) {
			racks := tasks.Services.Rack
			var embedded rack.Rack
			gomega.Expect(racks.NewRetrieve().
				Where(rack.MatchKeys(racks.EmbeddedKey)).
				Entry(&embedded).
				Exec(ctx, tasks.Services.DB)).To(gomega.Succeed())
			// Some devices are refused on a rack that does not run their integration.
			other := rack.Rack{Name: "Other", Integrations: embedded.Integrations}
			gomega.Expect(tasks.Services.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return racks.NewWriter(tx).Create(ctx, &other)
			})).To(gomega.Succeed())
			tasks.expectChanged(
				ctx,
				patch.Set{Path: []string{"rack"}, Value: other.Key},
			)
		})

		ginkgo.It("Should keep the config hash of each task on a device when the name "+
			"of the device changes", func(ctx ginkgo.SpecContext) {
			before := tasks.hashes(ctx)
			tasks.edit(ctx, patch.Set{
				Path:  []string{"name"},
				Value: "Renamed " + tasks.device.String(),
			})
			gomega.Expect(tasks.hashes(ctx)).To(gomega.Equal(before))
		})
	})
}
