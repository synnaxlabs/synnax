// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package device implements types and services for managing physical pieces of hardware
// in Synnax. This includes creating, retrieving, and updating devices.
// Package device reads the devices that releases before typed devices stored in one
// shared table. The Core keeps it only to move those devices to their typed tables and
// drop the rest when it starts.
package device

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device/versions"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for opening a Service.
type ServiceConfig struct {
	// DB is the Gorp database that holds the device table.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Status stores the statuses that the device migrations write.
	//
	// [REQUIRED]
	Status *status.Service
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override overrides parts of c with the valid parts of other.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.DB = override.Nil(c.DB, other.DB)
	c.Status = override.Nil(c.Status, other.Status)
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New("device")
	v.NotNil("db", c.DB)
	v.NotNil("status", c.Status)
	return v.Error()
}

// Service opens the device table, runs its migrations, and reads and deletes its rows.
type Service struct {
	table  *gorp.Table[Key, Device]
	status *status.Service
}

// OpenService opens the device table with the given configuration and runs its
// migrations.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	s := &Service{status: cfg.Status}
	if s.table, err = gorp.OpenTable(ctx, gorp.TableConfig[Key, Device]{
		DB:         cfg.DB,
		Name:       tableName,
		References: references(),
		Migrations: versions.NewMigrations(
			versions.MigrationsConfig{Status: cfg.Status},
		),
		Instrumentation: cfg.Instrumentation,
	}); err != nil {
		return nil, err
	}
	return s, nil
}

// Close implements io.Closer.
func (s *Service) Close() error { return s.table.Close() }

// NewRetrieve opens a new Retrieve query to fetch devices from the database.
func (s *Service) NewRetrieve() Retrieve {
	return Retrieve{gorp: s.table.NewRetrieve()}
}

// Delete deletes the devices with keys from tx, with every device they hold and the
// statuses of all of them.
func (s *Service) Delete(ctx context.Context, tx gorp.Tx, keys ...Key) error {
	var all []Device
	if err := s.table.NewRetrieve().Entries(&all).Exec(ctx, tx); err != nil {
		return err
	}
	owners := make([]resource.ID, 0, len(keys))
	for _, k := range held(all, keys) {
		owners = append(owners, ResourceID(k))
	}
	if err := s.status.NewWriter(tx).DeleteOwned(ctx, owners...); err != nil {
		return err
	}
	return s.table.NewDelete().Where(gorp.MatchKeys[Key, Device](keys...)).Exec(ctx, tx)
}

// held returns keys and the keys of every device in all that they hold, directly or
// through another device.
func held(all []Device, keys []Key) []Key {
	out := set.New(keys...)
	for grew := true; grew; {
		grew = false
		for _, d := range all {
			if d.Parent != nil && out.Contains(*d.Parent) && !out.Contains(d.Key) {
				out.Add(d.Key)
				grew = true
			}
		}
	}
	return out.Slice()
}
