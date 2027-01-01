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
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/ni"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Device edits", func() {
	var (
		env   *racktestutil.Services
		svc   *ni.Service
		tasks *tasktestutil.Tasks
		dev   device.Device
	)
	BeforeEach(func(ctx SpecContext) {
		env = racktestutil.OpenServices(ctx)
		svc = MustOpen(ni.OpenService(ctx, ni.ServiceConfig{
			DB:     env.DB,
			Status: env.Status,
			Scale:  MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: env.DB})),
		}))
		tasks = MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
			DB:     env.DB,
			Status: env.Status,
			Rack:   env.Rack,
			Stores: svc.Stores(),
		}))
		dev = device.Device{
			Rack:         env.Rack.EmbeddedKey,
			Name:         "Thermocouples",
			ResourceName: "Dev1",
			Alias:        "Dev1",
			Model:        "USB-6001",
		}
		Expect(env.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Devices.NewWriter(tx).Create(ctx, &dev)
		})).To(Succeed())
	})

	set := func(ctx context.Context, path string, value any) {
		GinkgoHelper()
		Expect(env.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Devices.NewWriter(tx).Apply(ctx, dev.Key, device.NewSetAction(
				device.SetPayload{Path: []string{path}, Value: value},
			))
		})).To(Succeed())
	}
	// create creates a task in store with one channel of the given type on the device.
	create := func(
		ctx context.Context,
		store config.Store,
		typ string,
		disabled bool,
	) task.Key {
		GinkgoHelper()
		ch := map[string]any{"key": "a", "device": dev.Key, "disabled": disabled}
		if typ != "" {
			ch["type"] = typ
		}
		return MustSucceed(tasks.Create(ctx, store, msgpack.EncodedJSON{
			"channels": []any{ch},
		}))
	}
	hash := func(ctx context.Context, key task.Key) string {
		GinkgoHelper()
		var t task.Task
		Expect(tasks.NewRetrieve().
			Where(task.MatchKeys(key)).
			Entry(&t).
			Exec(ctx, env.DB)).To(Succeed())
		Expect(t.ConfigHash).ToNot(BeEmpty())
		return t.ConfigHash
	}

	DescribeTable(
		"Should change the config hash of a task only with the alias of its device",
		func(ctx SpecContext, store func() config.Store, typ string) {
			key := create(ctx, store(), typ, false)
			before := hash(ctx, key)
			set(ctx, "name", "Renamed")
			Expect(hash(ctx, key)).To(Equal(before))
			set(ctx, "alias", "Dev7")
			Expect(hash(ctx, key)).ToNot(Equal(before))
		},
		Entry(
			"analog read",
			func() config.Store { return svc.AnalogRead },
			"ai_voltage",
		),
		Entry(
			"analog read of the built-in sensor",
			func() config.Store { return svc.AnalogRead },
			"ai_temp_builtin",
		),
		Entry(
			"analog write",
			func() config.Store { return svc.AnalogWrite },
			"ao_voltage",
		),
		Entry(
			"counter read",
			func() config.Store { return svc.CounterRead },
			"ci_frequency",
		),
		Entry("digital read", func() config.Store { return svc.DigitalRead }, ""),
		Entry("digital write", func() config.Store { return svc.DigitalWrite }, ""),
	)

	It("Should keep the config hash of a task whose channel on the device is disabled",
		func(ctx SpecContext) {
			key := create(ctx, svc.AnalogRead, "ai_voltage", true)
			before := hash(ctx, key)
			set(ctx, "alias", "Dev7")
			Expect(hash(ctx, key)).To(Equal(before))
		})

	It("Should refuse a replacement that a task uses", func(ctx SpecContext) {
		create(ctx, svc.AnalogRead, "ai_voltage", false)
		old := device.Device{
			Rack:         dev.Rack,
			Name:         "Pressures",
			ResourceName: "Dev2",
			Alias:        "Dev2",
			Model:        dev.Model,
		}
		err := env.DB.WithTx(ctx, func(tx gorp.Tx) error {
			w := svc.Devices.NewWriter(tx)
			if err := w.Create(ctx, &old); err != nil {
				return err
			}
			return w.Replace(ctx, old.Key, dev.Key)
		})
		_, restricted := errors.AsType[gorp.RestrictError](err)
		Expect(restricted).To(BeTrue())
	})
})
