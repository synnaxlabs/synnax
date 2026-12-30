// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v2 holds the version 2 format of a stored NI device, which is the current
// format. It migrates version 1 devices to it.
package v2

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	v1 "github.com/synnaxlabs/synnax/pkg/service/ni/device/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"go.uber.org/zap"
)

// Migration lifts stored NI devices from v1 to v2. Each device has no hardware until
// the Driver reads it. Of the ports that write into one channel, the device keeps the
// first in port number order, and the migration logs each port it removes the channel
// from.
var Migration = migrate.NewInstrumentedEntry("v63_ni_device_hardware", migrateDevice)

func migrateDevice(
	ctx context.Context,
	old v1.Device,
	ins alamos.Instrumentation,
) (Device, error) {
	d, err := MigrateDevice(ctx, old)
	if err != nil {
		return Device{}, err
	}
	for _, pc := range DropRepeats(&d) {
		LogDroppedRepeat(ins, d.Key.String(), d.Name, pc)
	}
	return d, nil
}

// LogDroppedRepeat logs that the device with key and name no longer holds the channel
// of pc at its port, as another port writes into the channel.
func LogDroppedRepeat(ins alamos.Instrumentation, key, name string, pc PortChannel) {
	ins.L.Warn(
		"dropped an NI port that repeats the channel of another port",
		zap.String("key", key),
		zap.String("name", name),
		zap.String("port", pc.Port),
		zap.Uint32("channel", uint32(pc.Channel)),
	)
}

// MigrateDevice lifts a v1 device to v2. The empty serial or identifier that v1 stored
// for simulated hardware or an unconfigured device becomes absent.
func MigrateDevice(ctx context.Context, old v1.Device) (Device, error) {
	d, err := autoMigrateDevice(ctx, old)
	if err != nil {
		return Device{}, err
	}
	d.Serial = lo.EmptyableToPtr(old.Serial)
	if old.Identifier != "" {
		d.Identifier = new(old.Identifier)
	}
	return d, nil
}

// NewNameMigration returns the migration that corrects the name of each stored NI
// device that breaks the rule of resource.Name. It gives the corrected name to the
// status that the NI device owns in statuses.
func NewNameMigration(statuses *status.Service) gorp.Migration {
	return resource.NewNameMigration[Key](
		"NI device",
		func(d *Device) string { return d.Name },
		func(d *Device, name string) { d.Name = name },
		func(ctx context.Context, tx gorp.Tx, d *Device) error {
			// A user can delete the status of an NI device that still exists.
			return errors.Skip(statuses.NewWriter(tx).RenameOwned(
				ctx,
				resource.ID{Type: resource.TypeNIDevice, Key: d.Key.String()},
				d.Name,
			), query.ErrNotFound)
		},
	)
}
