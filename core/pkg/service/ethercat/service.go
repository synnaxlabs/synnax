// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package ethercat stores the EtherCAT masters, slaves, and task configs that the
// Driver uses to run EtherCAT tasks. It also moves legacy EtherCAT devices into its own
// tables.
package ethercat

import (
	"context"
	"encoding/json/v2"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/versions"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/versions/legacy"
	v2 "github.com/synnaxlabs/synnax/pkg/service/ethercat/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/ethercat/versions/v3"
	v4 "github.com/synnaxlabs/synnax/pkg/service/ethercat/versions/v4"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	xconfig "github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/service"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for opening the EtherCAT service.
type ServiceConfig struct {
	// DB is the database config records, masters, and slaves are stored in.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Status stores the status of each master and slave.
	//
	// [REQUIRED]
	Status *status.Service
	// Signals publishes master and slave changes.
	//
	// [OPTIONAL]
	Signals *signals.Provider
	// Device reads the slave devices whose discovered PDO entries address channels.
	//
	// [REQUIRED]
	Device *device.Service
	// Legacy holds the slaves that open moves into the master and slave tables, before
	// the config stores open. Nil leaves the legacy slaves in place.
	//
	// [OPTIONAL]
	Legacy *device.Service
	alamos.Instrumentation
}

var _ xconfig.Config[ServiceConfig] = ServiceConfig{}

// Override implements xconfig.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.DB = override.Nil(c.DB, other.DB)
	c.Device = override.Nil(c.Device, other.Device)
	c.Status = override.Nil(c.Status, other.Status)
	c.Signals = override.Nil(c.Signals, other.Signals)
	c.Legacy = override.Nil(c.Legacy, other.Legacy)
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	return c
}

// Validate implements xconfig.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New("ethercat.service")
	v.NotNil("db", c.DB)
	v.NotNil("device", c.Device)
	v.NotNil("status", c.Status)
	return v.Error()
}

// Service owns the EtherCAT masters, slaves, and stored configuration records of the
// EtherCAT task types.
type Service struct {
	// Masters stores EtherCAT masters.
	Masters *master.Service
	// Slaves stores EtherCAT slaves.
	Slaves *slave.Service
	// Read stores ethercat_read task configuration records.
	Read *config.Service[ReadConfig]
	// Write stores ethercat_write task configuration records.
	Write *config.Service[WriteConfig]
	// Scan stores ethercat_scan task configuration records.
	Scan   *config.Service[ScanConfig]
	closer xio.MultiCloser
}

// OpenService opens the EtherCAT service with the provided configuration.
// If error is nil, the service is ready for use and must be closed by calling Close
// to prevent resource leaks.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (s *Service, err error) {
	cfg, err := xconfig.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	slaves := slavesOf(cfg.Device)
	s = &Service{}
	cleanup, ok := service.NewOpener(ctx, &s.closer)
	defer func() { err = cleanup(err) }()
	if s.Masters, err = master.OpenService(ctx, master.ServiceConfig{
		DB:              cfg.DB,
		Status:          cfg.Status,
		Signals:         cfg.Signals,
		Instrumentation: cfg.Instrumentation,
	}); !ok(err, s.Masters) {
		return nil, err
	}
	if s.Slaves, err = slave.OpenService(ctx, slave.ServiceConfig{
		DB:              cfg.DB,
		Status:          cfg.Status,
		Signals:         cfg.Signals,
		Instrumentation: cfg.Instrumentation,
	}); !ok(err, s.Slaves) {
		return nil, err
	}
	if cfg.Legacy != nil {
		if err = gorp.Migrate(ctx, gorp.MigrateConfig{
			Instrumentation: cfg.Instrumentation,
			DB:              cfg.DB,
			Namespace:       "ethercat_cutover",
			Migrations:      []gorp.Migration{s.legacyMigration(cfg)},
		}); !ok(err, nil) {
			return nil, err
		}
	}
	if s.Read, err = config.OpenService(
		ctx, config.ServiceConfig[ReadConfig]{
			DB:              cfg.DB,
			References:      readConfigReferences(),
			Instrumentation: cfg.Instrumentation,
			Type:            "ethercat_read",
			LegacyVersion:   legacy.LastVersion,
			Ladder:          versions.ReadConfigLadder,
			Legacy:          &legacy.Read,
			Migrations: []gorp.Migration{
				v2.NewReadMigration(slaves),
				v3.ReadMigration,
				v4.ReadMigration,
			},
			SetEntryKey: (*ReadConfig).SetKey,
			PatchEntry:  (*ReadConfig).Patch,
			HashEntry:   (*ReadConfig).HashContent,
			ResolveEntry: func(
				ctx context.Context,
				snap gorp.Snapshot,
				_ string,
				_, c *ReadConfig,
			) (func(context.Context, gorp.Tx) error, error) {
				return nil, v4.ResolveReadConfig(ctx, snap, slaves, c)
			},
			ValidateEntry: func(c *ReadConfig) error {
				v := validate.New("ethercat.ReadConfig")
				v.Exec(c.Validate)
				v.GreaterThan("stream_rate", c.StreamRate, 0)
				return v.Error()
			},
		},
	); !ok(err, s.Read) {
		return nil, err
	}
	if s.Write, err = config.OpenService(
		ctx, config.ServiceConfig[WriteConfig]{
			DB:              cfg.DB,
			References:      writeConfigReferences(),
			Instrumentation: cfg.Instrumentation,
			Type:            "ethercat_write",
			LegacyVersion:   legacy.LastVersion,
			Ladder:          versions.WriteConfigLadder,
			Legacy:          &legacy.Write,
			Migrations: []gorp.Migration{
				v2.NewWriteMigration(slaves),
				v3.WriteMigration,
				v4.WriteMigration,
			},
			SetEntryKey: (*WriteConfig).SetKey,
			PatchEntry:  (*WriteConfig).Patch,
			HashEntry:   (*WriteConfig).HashContent,
			ResolveEntry: func(
				ctx context.Context,
				snap gorp.Snapshot,
				_ string,
				_, c *WriteConfig,
			) (func(context.Context, gorp.Tx) error, error) {
				return nil, v4.ResolveWriteConfig(ctx, snap, slaves, c)
			},
			ValidateEntry: (*WriteConfig).Validate,
		},
	); !ok(err, s.Write) {
		return nil, err
	}
	if s.Scan, err = config.OpenService(
		ctx, config.ServiceConfig[ScanConfig]{
			DB:              cfg.DB,
			Instrumentation: cfg.Instrumentation,
			Type:            "ethercat_scan",
			LegacyVersion:   legacy.LastVersion,
			Ladder:          versions.ScanConfigLadder,
			Legacy:          &legacy.Scan,
			SetEntryKey:     (*ScanConfig).SetKey,
			PatchEntry:      (*ScanConfig).Patch,
			HashEntry:       (*ScanConfig).HashContent,
			ValidateEntry:   (*ScanConfig).Validate,
		},
	); !ok(err, s.Scan) {
		return nil, err
	}
	return s, nil
}

// Close closes the service and releases the resources it holds. Close is not safe
// to call concurrently with any other service methods.
func (s *Service) Close() error { return s.closer.Close() }

// Stores returns the config stores the service owns, for registry assembly.
func (s *Service) Stores() []config.Store {
	return []config.Store{s.Read, s.Write, s.Scan}
}

// slavesOf reads the PDO entries that the scan of each EtherCAT slave stored in its
// device properties.
func slavesOf(svc *device.Service) v2.Slaves {
	return func(
		ctx context.Context,
		snap gorp.Snapshot,
		keys []string,
	) (map[string]v2.Slave, error) {
		var devices []device.Device
		if err := svc.NewRetrieve().
			Where(device.And(device.MatchKeys(keys...), device.MatchMakes("ethercat"))).
			Entries(&devices).
			Exec(ctx, snap); err != nil {
			return nil, err
		}
		slaves := make(map[string]v2.Slave, len(devices))
		for _, d := range devices {
			var props struct {
				PDOs v2.Slave `json:"pdos"`
			}
			b, err := json.Marshal(d.Properties)
			if err != nil {
				return nil, errors.Wrapf(err, "device %s properties", d.Key)
			}
			if err = json.Unmarshal(b, &props); err != nil {
				return nil, errors.Wrapf(err, "device %s properties", d.Key)
			}
			slaves[d.Key] = props.PDOs
		}
		return slaves, nil
	}
}
