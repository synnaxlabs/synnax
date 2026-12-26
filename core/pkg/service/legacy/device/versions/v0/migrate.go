// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v0 holds the frozen version 0 format of a legacy device. Migrations read it
// to upgrade stored legacy devices to version 1.
package v0

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// MigrationConfig is the configuration for newMigration.
type MigrationConfig struct {
	// Status is the status service used to backfill unknown statuses for devices
	// missing them.
	Status *status.Service
}

// newMigration returns the v0 migration, which backfills an unknown status for every
// device missing one.
func newMigration(cfg MigrationConfig) gorp.Migration {
	return migrate.New(
		"v0.status_backfill",
		func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
			reader := gorp.WrapReader[Key, *Device](tx)
			iter, err := reader.OpenIterator(gorp.IterOptions{})
			if err != nil {
				return err
			}
			defer func() {
				err = errors.Combine(err, iter.Close())
			}()

			var devices []Device
			for iter.First(); iter.Valid(); iter.Next() {
				d := iter.Value()
				if err := iter.Error(); err != nil {
					return err
				}
				devices = append(devices, *d)
			}
			if len(devices) == 0 {
				return nil
			}

			statuses := make([]status.Status[StatusDetails], len(devices))
			for i, d := range devices {
				statuses[i] = status.Status[StatusDetails]{
					Owner:   new(d.ResourceID()),
					Name:    d.Name,
					Time:    telem.Now(),
					Variant: status.VariantWarning,
					Message: d.Name + " state unknown",
					Details: StatusDetails{Rack: d.Rack, Device: d.Key},
				}
			}
			return cfg.Status.SetMissing(ctx, tx, statuses)
		},
	)
}

// codecMigration re-encodes stored devices from MessagePack to Orc.
var codecMigration = migrate.Codec[Key, Device]("msgpack_to_orc")

// NewMigrations returns the ordered set of migrations introduced at this version.
func NewMigrations(cfg MigrationConfig) []gorp.Migration {
	return []gorp.Migration{newMigration(cfg), codecMigration}
}

// NormalizeKeys re-keys Device rows stored under the pre-v0.54 key format.
var NormalizeKeys = migrate.NormalizeKeys[Key, Device]("Device")
