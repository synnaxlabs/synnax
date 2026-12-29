// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package modbus stores the Modbus servers and task configs that the Driver uses to run
// Modbus tasks. It also moves legacy Modbus devices into its server table.
package modbus

import (
	"context"
	"slices"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	legacydevice "github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	"github.com/synnaxlabs/synnax/pkg/service/modbus/versions"
	"github.com/synnaxlabs/synnax/pkg/service/modbus/versions/legacy"
	v2 "github.com/synnaxlabs/synnax/pkg/service/modbus/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/modbus/versions/v3"
	v4 "github.com/synnaxlabs/synnax/pkg/service/modbus/versions/v4"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	taskversions "github.com/synnaxlabs/synnax/pkg/service/task/versions"
	taskv2 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v2"
	xconfig "github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/content"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/service"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for opening the Modbus service.
type ServiceConfig struct {
	// DB is the database config records and servers are stored in.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Status stores the status of each server.
	//
	// [REQUIRED]
	Status *status.Service
	// Signals publishes server changes.
	//
	// [OPTIONAL]
	Signals *signals.Provider
	// Legacy holds the devices that open moves into the server table, before the config
	// stores open. Nil leaves the legacy devices in place.
	//
	// [OPTIONAL]
	Legacy *legacydevice.Service
	// Channel gives the data type of each binding that open moves from Legacy.
	//
	// [REQUIRED] when Legacy is set.
	Channel *channel.Service
	// Scale stores the scales that read channels use.
	//
	// [REQUIRED]
	Scale *scale.Service
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL]
	alamos.Instrumentation
}

var _ xconfig.Config[ServiceConfig] = ServiceConfig{}

// Override implements xconfig.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.DB = override.Nil(c.DB, other.DB)
	c.Status = override.Nil(c.Status, other.Status)
	c.Signals = override.Nil(c.Signals, other.Signals)
	c.Legacy = override.Nil(c.Legacy, other.Legacy)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Scale = override.Nil(c.Scale, other.Scale)
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	return c
}

// Validate implements xconfig.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("status", c.Status)
	v.NotNil("scale", c.Scale)
	if c.Legacy != nil {
		v.NotNil("channel", c.Channel)
	}
	return v.Error()
}

// Service owns the Modbus servers and the stored configuration records of the Modbus
// task types.
type Service struct {
	// Servers stores Modbus servers.
	Servers *server.Service
	// Read stores modbus_read task configuration records.
	Read *config.Service[ReadConfig, *ReadConfig]
	// Write stores modbus_write task configuration records.
	Write *config.Service[WriteConfig, *WriteConfig]
	// Scan stores modbus_scan task configuration records.
	Scan   *config.Service[ScanConfig, *ScanConfig]
	closer xio.MultiCloser
}

var (
	readMigrations = []gorp.Migration{
		v2.ReadMigration,
		v3.ReadMigration,
		v4.ReadMigration,
	}
	writeMigrations = []gorp.Migration{
		v2.WriteMigration,
		v3.WriteMigration,
		v4.WriteMigration,
	}
)

// ScanTaskType is the type of the task that tests and watches Modbus servers.
const ScanTaskType = "modbus_scan"

// danglingServers clears each config reference to a server that did not move into the
// server table, such as a dropped device.
const danglingServers = "v63_modbus_config_dangling_servers"

// cutover moves the legacy devices into the server table. It first brings the stored
// read and write configs to their current shape, and the stored tasks to the shape
// that holds configs inline, since the move reads them before their tables open. The
// tables then skip those migrations, and clear the references to servers that did not
// move.
func (s *Service) cutover(ctx context.Context, cfg ServiceConfig) error {
	for ns, migrations := range map[string][]gorp.Migration{
		types.Name[ReadConfig]():  readMigrations,
		types.Name[WriteConfig](): writeMigrations,
		types.Name[taskv2.Task](): taskversions.NewInlineMigrations(
			taskversions.MigrationsConfig{Status: cfg.Status},
		),
	} {
		if err := gorp.Migrate(ctx, gorp.MigrateConfig{
			Instrumentation: cfg.Instrumentation,
			DB:              cfg.DB,
			Namespace:       ns,
			Migrations:      migrations,
		}); err != nil {
			return err
		}
	}
	return gorp.Migrate(ctx, gorp.MigrateConfig{
		Instrumentation: cfg.Instrumentation,
		DB:              cfg.DB,
		Namespace:       "modbus_cutover",
		Migrations:      []gorp.Migration{s.legacyMigration(cfg)},
	})
}

// OpenService opens the Modbus service with the provided configuration. If error is
// nil, the service is ready for use and must be closed by calling Close to prevent
// resource leaks.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (s *Service, err error) {
	cfg, err := xconfig.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	s = &Service{}
	cleanup, ok := service.NewOpener(ctx, &s.closer)
	defer func() { err = cleanup(err) }()
	if s.Servers, err = server.OpenService(ctx, hardware.Config{
		DB:              cfg.DB,
		Status:          cfg.Status,
		Signals:         cfg.Signals,
		Instrumentation: cfg.Instrumentation,
	}); !ok(err, s.Servers) {
		return nil, err
	}
	if cfg.Legacy != nil {
		if err = s.cutover(ctx, cfg); !ok(err, nil) {
			return nil, err
		}
	}
	if s.Read, err = config.OpenService(
		ctx, readServiceConfig(cfg, s.Servers),
	); !ok(err, s.Read) {
		return nil, err
	}
	if s.Write, err = config.OpenService(
		ctx, writeServiceConfig(cfg, s.Servers),
	); !ok(err, s.Write) {
		return nil, err
	}
	if s.Scan, err = config.OpenService(
		ctx, config.ServiceConfig[ScanConfig, *ScanConfig]{
			DB:              cfg.DB,
			Instrumentation: cfg.Instrumentation,
			Type:            ScanTaskType,
			Rates:           scanRates,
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

// readServiceConfig returns the config of the store of read tasks, whose devices
// servers holds.
func readServiceConfig(
	cfg ServiceConfig,
	servers *server.Service,
) config.ServiceConfig[ReadConfig, *ReadConfig] {
	return config.ServiceConfig[ReadConfig, *ReadConfig]{
		DB:              cfg.DB,
		References:      readConfigReferences(),
		Points:          readPoints,
		Instrumentation: cfg.Instrumentation,
		Type:            "modbus_read",
		Rates:           readRates,
		LegacyVersion:   legacy.LastVersion,
		Ladder:          versions.ReadConfigLadder,
		Legacy:          &legacy.Read,
		Migrations: append(
			slices.Clip(readMigrations),
			gorp.DanglingMigration(danglingServers),
			readSamplesMigration,
		),
		SetEntryKey: (*ReadConfig).SetKey,
		PatchEntry:  (*ReadConfig).Patch,
		HashEntry:   (*ReadConfig).HashContent,
		HashReferences: func(
			ctx context.Context,
			snap gorp.Snapshot,
			c *ReadConfig,
			h *content.Hash,
		) error {
			if err := servers.Hash(ctx, snap, h, c.Device); err != nil {
				return err
			}
			return cfg.Scale.Hash(ctx, snap, h, scalesOf(c)...)
		},
		HashedTables:  append(server.HashedTables(), scale.HashedTables()...),
		UpgradeEntry:  fitRead,
		ValidateEntry: validateReadConfig,
		ValidateSave:  (*ReadConfig).ValidateSave,
	}
}

// writeServiceConfig returns the config of the store of write tasks, whose devices
// servers holds.
func writeServiceConfig(
	cfg ServiceConfig,
	servers *server.Service,
) config.ServiceConfig[WriteConfig, *WriteConfig] {
	return config.ServiceConfig[WriteConfig, *WriteConfig]{
		DB:              cfg.DB,
		References:      writeConfigReferences(),
		Points:          writePoints,
		Instrumentation: cfg.Instrumentation,
		Type:            "modbus_write",
		LegacyVersion:   legacy.LastVersion,
		Ladder:          versions.WriteConfigLadder,
		Legacy:          &legacy.Write,
		Migrations: append(
			slices.Clip(writeMigrations),
			gorp.DanglingMigration(danglingServers),
		),
		SetEntryKey: (*WriteConfig).SetKey,
		PatchEntry:  (*WriteConfig).Patch,
		HashEntry:   (*WriteConfig).HashContent,
		HashReferences: func(
			ctx context.Context,
			snap gorp.Snapshot,
			c *WriteConfig,
			h *content.Hash,
		) error {
			return servers.Hash(ctx, snap, h, c.Device)
		},
		HashedTables:  server.HashedTables(),
		ValidateEntry: validateWriteConfig,
	}
}

// Close closes the service and releases the resources it holds. Close is not safe
// to call concurrently with any other service methods.
func (s *Service) Close() error { return s.closer.Close() }

// Stores returns the config stores the service owns, for registry assembly.
func (s *Service) Stores() []config.Store {
	return []config.Store{s.Read, s.Write, s.Scan}
}

// scalesOf returns the scale of each enabled channel of c that uses one.
func scalesOf(c *ReadConfig) []scale.Key {
	var keys []scale.Key
	for _, ch := range c.Channels {
		if ch.Base().Disabled {
			continue
		}
		var key *scale.Key
		switch v := ch.Variant.(type) {
		case HoldingRegisterReadChannel:
			key = v.Scale
		case InputRegisterReadChannel:
			key = v.Scale
		}
		if key != nil {
			keys = append(keys, *key)
		}
	}
	return keys
}

func readRates(c *ReadConfig) []*telem.Rate {
	return []*telem.Rate{&c.SampleRate, &c.StreamRate}
}

func scanRates(c *ScanConfig) []*telem.Rate {
	return []*telem.Rate{&c.Rate}
}
