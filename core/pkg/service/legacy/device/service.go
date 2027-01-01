// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package device reads the devices that releases before typed devices stored in one
// shared table. The Core keeps it only to move those devices to their typed tables and
// drop the rest when it starts.
package device

import (
	"context"
	"strings"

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
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("status", c.Status)
	return v.Error()
}

// Service opens the device table, runs its migrations, and reads and deletes its rows.
type Service struct {
	table  *gorp.Table[Key, *Device]
	parent *gorp.KeyReference[Key, *Device, Key]
	status *status.Service
}

// OpenService opens the device table with the given configuration and runs its
// migrations.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	s := &Service{status: cfg.Status, parent: newParentReference()}
	if s.table, err = gorp.OpenTable(ctx, gorp.TableConfig[Key, *Device]{
		DB:         cfg.DB,
		Name:       tableName,
		References: references(s.parent),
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

// NewRetrieve opens a query that reads legacy devices.
func (s *Service) NewRetrieve() gorp.Retrieve[Key, *Device] {
	return s.table.NewRetrieve()
}

// RetrieveMake returns the devices whose make is mk in any case, read through tx.
func (s *Service) RetrieveMake(
	ctx context.Context,
	tx gorp.Tx,
	mk string,
) ([]Device, error) {
	var devices []Device
	err := gorp.BindValues(
		s.NewRetrieve().Where(gorp.Match[Key, *Device](func(
			_ gorp.Context,
			d *Device,
		) (bool, error) {
			return strings.EqualFold(d.Make, mk), nil
		})),
		&devices,
	).Exec(ctx, tx)
	return devices, err
}

// Delete deletes the devices with keys from tx, with every device they hold and the
// statuses of all of them.
func (s *Service) Delete(ctx context.Context, tx gorp.Tx, keys ...Key) error {
	all, err := s.held(ctx, tx, keys)
	if err != nil {
		return err
	}
	owners := make([]resource.ID, 0, len(all))
	for _, k := range all {
		owners = append(owners, Device{Key: k}.ResourceID())
	}
	if err = s.status.NewWriter(tx).DeleteOwned(ctx, owners...); err != nil {
		return err
	}
	return s.table.NewDelete().
		Where(gorp.MatchKeys[Key, *Device](keys...)).
		Exec(ctx, tx)
}

// held returns keys and the keys of every device that they hold, directly or through
// another device. It reads only the devices it returns.
func (s *Service) held(ctx context.Context, tx gorp.Tx, keys []Key) ([]Key, error) {
	out := set.New(keys...)
	for level := keys; len(level) > 0; {
		var children []Device
		if err := gorp.BindValues(
			s.table.NewRetrieve().Where(s.parent.Filter(level...)), &children,
		).Exec(ctx, tx); err != nil {
			return nil, err
		}
		level = level[:0:0]
		for _, c := range children {
			if !out.Contains(c.Key) {
				out.Add(c.Key)
				level = append(level, c.Key)
			}
		}
	}
	return out.Slice(), nil
}

// Move calls move on each device of rows and then deletes the device from s. It then
// reports the renames that the moves add to statuses.
func (s *Service) Move(
	ctx context.Context,
	tx gorp.Tx,
	ins alamos.Instrumentation,
	statuses *status.Service,
	rows []Device,
	move func(d Device, renames *Renames) error,
) error {
	var renames Renames
	for _, d := range rows {
		if err := move(d, &renames); err != nil {
			return err
		}
		if err := s.Delete(ctx, tx, d.Key); err != nil {
			return err
		}
	}
	return renames.Report(ctx, tx, ins, statuses)
}
