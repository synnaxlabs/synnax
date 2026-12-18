// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package device_test

import (
	"context"
	"strconv"
	"testing"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/testutil/memkv"
)

const (
	benchChassis = 125
	benchSlots   = 16
)

// BenchmarkDelete deletes 2000 NI modules one at a time in one transaction, as a
// cutover does.
func BenchmarkDelete(b *testing.B) {
	ctx := context.Background()
	for b.Loop() {
		b.StopTimer()
		db, svc, rackKey, stop := openBench(ctx, b)
		tx := db.OpenTx()
		w := gorp.WrapWriter[device.Key, *device.Device](tx)
		modules := make([]device.Key, 0, benchChassis*benchSlots)
		for c := range benchChassis {
			chassis := benchDevice("chassis-"+strconv.Itoa(c), rackKey)
			must(b, w.Set(ctx, &chassis))
			for m := range benchSlots {
				module := benchDevice(chassis.Key+"-"+strconv.Itoa(m), rackKey)
				module.Parent = &chassis.Key
				must(b, w.Set(ctx, &module))
				modules = append(modules, module.Key)
			}
		}
		b.StartTimer()
		for _, k := range modules {
			must(b, svc.Delete(ctx, tx, k))
		}
		b.StopTimer()
		must(b, tx.Close())
		must(b, svc.Close())
		stop()
		must(b, db.Close())
		b.StartTimer()
	}
}

func openBench(
	ctx context.Context,
	b *testing.B,
) (*gorp.DB, *device.Service, rack.Key, func()) {
	b.Helper()
	db := gorp.Wrap(memkv.New())
	runCtx, cancel := context.WithCancel(ctx)
	ran := make(chan error, 1)
	go func() { ran <- db.Run(runCtx) }()
	stop := func() {
		cancel()
		if err := <-ran; err != nil && !errors.Is(err, context.Canceled) {
			b.Fatal(err)
		}
	}
	_, err := label.OpenService(ctx, label.ServiceConfig{DB: db})
	must(b, err)
	stat, err := status.OpenService(ctx, status.ServiceConfig{DB: db})
	must(b, err)
	roleSvc, err := role.OpenService(ctx, role.ServiceConfig{DB: db})
	must(b, err)
	driverRole, err := racktestutil.CreateDriverRole(ctx, db, roleSvc)
	must(b, err)
	rackSvc, err := rack.OpenService(ctx, rack.ServiceConfig{
		DB:         db,
		HostKey:    1,
		Status:     stat,
		DriverRole: driverRole,
	})
	must(b, err)
	svc, err := device.OpenService(ctx, device.ServiceConfig{DB: db, Status: stat})
	must(b, err)
	return db, svc, rackSvc.EmbeddedKey, stop
}

func benchDevice(key string, r rack.Key) device.Device {
	return device.Device{
		Key:      key,
		Rack:     r,
		Location: key,
		Name:     key,
		Make:     "NI",
		Model:    "NI 9205",
		Properties: map[string]any{
			"identifier":  key,
			"analogInput": map[string]any{"portCount": 32},
		},
	}
}

func must(b *testing.B, err error) {
	b.Helper()
	if err != nil {
		b.Fatal(err)
	}
}
