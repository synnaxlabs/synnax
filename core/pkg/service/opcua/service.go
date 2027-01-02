// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package opcua stores the OPC UA servers and task configs that the Driver uses to run
// OPC UA tasks. It also moves legacy OPC UA devices into its server table.
package opcua

import (
	"context"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/report"
	legacydevice "github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/opcua/server"
	"github.com/synnaxlabs/synnax/pkg/service/opcua/versions"
	"github.com/synnaxlabs/synnax/pkg/service/opcua/versions/legacy"
	v3 "github.com/synnaxlabs/synnax/pkg/service/opcua/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	taskversions "github.com/synnaxlabs/synnax/pkg/service/task/versions"
	xconfig "github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/content"
	"github.com/synnaxlabs/x/encoding/msgpack"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/service"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for opening the OPC UA service.
type ServiceConfig struct {
	// DB is the database config records and servers are stored in.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Status stores the status of each server.
	//
	// [REQUIRED]
	Status *status.Service
	// Secret holds the password of each server.
	//
	// [REQUIRED]
	Secret *secret.Service
	// Certificate holds the certificates of each server.
	//
	// [REQUIRED]
	Certificate *certificate.Service
	// Signals publishes server changes.
	//
	// [OPTIONAL]
	Signals *signals.Provider
	// Legacy holds the devices that open moves into the server table, before the task
	// config tables open. Nil leaves the legacy devices in place.
	//
	// [OPTIONAL]
	Legacy *legacydevice.Service
	// Channel reads the channels of configs and of the read bindings that open moves
	// from Legacy, to find the data types of the slots and which entry gives the time
	// of a task.
	//
	// [REQUIRED]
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
	c.Secret = override.Nil(c.Secret, other.Secret)
	c.Certificate = override.Nil(c.Certificate, other.Certificate)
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
	v.NotNil("secret", c.Secret)
	v.NotNil("certificate", c.Certificate)
	v.NotNil("channel", c.Channel)
	v.NotNil("scale", c.Scale)
	return v.Error()
}

// Service owns the OPC UA servers and the stored configuration records of the OPC UA
// task types.
type Service struct {
	// Servers stores OPC UA servers.
	Servers *server.Service
	// Read stores opc_read task configuration records.
	Read *config.Service[ReadConfig, *ReadConfig]
	// Write stores opc_write task configuration records.
	Write *config.Service[WriteConfig, *WriteConfig]
	// Scan stores opc_scan task configuration records.
	Scan   *config.Service[ScanConfig, *ScanConfig]
	closer xio.MultiCloser
}

// ScanTaskType is the type of the task that tests and browses OPC UA servers.
const ScanTaskType = "opc_scan"

// danglingServers clears each config reference to a server that did not move into the
// typed server table, such as a dropped device.
const danglingServers = "v63_opcua_config_dangling_servers"

// OpenService opens the OPC UA service with the provided configuration. If error is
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
	if s.Servers, err = server.OpenService(ctx, server.ServiceConfig{
		DB:              cfg.DB,
		Status:          cfg.Status,
		Certificate:     cfg.Certificate,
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
		ctx, readServiceConfig(cfg),
	); !ok(err, s.Read) {
		return nil, err
	}
	if s.Write, err = config.OpenService(
		ctx, writeServiceConfig(cfg),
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

// writeServiceConfig returns the config of the store of write tasks.
func writeServiceConfig(
	cfg ServiceConfig,
) config.ServiceConfig[WriteConfig, *WriteConfig] {
	return config.ServiceConfig[WriteConfig, *WriteConfig]{
		DB:         cfg.DB,
		References: writeConfigReferences(),
		Points:     writePoints,
		Placement: config.NewTextPlacement(
			"node_id",
			func(c *WriteConfig) []WriteChannel { return c.Channels },
			func(ch WriteChannel) (string, string) { return ch.Key, ch.NodeID },
			config.NotShared,
		),
		Slots:           writeSlots(cfg.Channel),
		Instrumentation: cfg.Instrumentation,
		Type:            "opc_write",
		Migrations: []gorp.Migration{
			v3.WriteMigration,
			gorp.DanglingMigration(danglingServers),
		},
		LegacyVersion: legacy.LastVersion,
		Ladder:        versions.WriteConfigLadder,
		SetEntryKey:   (*WriteConfig).SetKey,
		PatchEntry:    (*WriteConfig).Patch,
		HashEntry:     (*WriteConfig).HashContent,
		ImportEntry: taskversions.ImportReplaced(
			cfg.Status, cfg.Instrumentation,
			func(c *WriteConfig) []taskversions.Output { return outputsOf(c.Channels) },
			func(c *WriteConfig, i int) { c.Channels[i].Disabled = true },
		),
	}
}

// importRead returns the function that upgrades a read config from an older file.
func importRead(cfg ServiceConfig) func(
	context.Context,
	gorp.Tx,
	string,
	imex.ImportOptions,
	bool,
	*ReadConfig,
) error {
	return func(
		ctx context.Context,
		tx gorp.Tx,
		name string,
		opts imex.ImportOptions,
		older bool,
		c *ReadConfig,
	) error {
		if !older {
			return nil
		}
		warning, ok, err := importTimes(ctx, tx, name, c)
		if err != nil {
			return err
		}
		held, err := heldTypes(ctx, tx, cfg.Channel, c)
		if err != nil {
			return err
		}
		f := nodeFiller{held: held}
		for i, ch := range c.Channels {
			if ch.DataType != nil && f.clearType(ch.DataType, ch.Channel) {
				c.Channels[i].DataType = nil
			}
		}
		if !ok {
			return nil
		}
		return report.Write(ctx, tx, opts, cfg.Status, cfg.Instrumentation, warning)
	}
}

// readServiceConfig returns the config of the store of read tasks.
func readServiceConfig(
	cfg ServiceConfig,
) config.ServiceConfig[ReadConfig, *ReadConfig] {
	return config.ServiceConfig[ReadConfig, *ReadConfig]{
		DB:         cfg.DB,
		References: readConfigReferences(),
		Points:     readPoints,
		Placement: config.NewTextPlacement(
			"node_id",
			func(c *ReadConfig) []ReadChannel { return c.Channels },
			func(ch ReadChannel) (string, string) { return ch.Key, ch.NodeID },
			config.Shared,
		),
		Slots:           readSlots(cfg.Channel),
		Instrumentation: cfg.Instrumentation,
		Type:            "opc_read",
		Rates:           readRates,
		Migrations: slices.Concat(readMigrations(), []gorp.Migration{
			v3.ReadMigration,
			gorp.DanglingMigration(danglingServers),
			readSamplesMigration,
		}),
		LegacyVersion: legacy.LastVersion,
		Ladder:        versions.ReadConfigLadder,
		Legacy:        &legacy.Read,
		SetEntryKey:   (*ReadConfig).SetKey,
		PatchEntry:    (*ReadConfig).Patch,
		HashEntry:     (*ReadConfig).HashContent,
		HashReferences: func(
			ctx context.Context,
			snap gorp.Snapshot,
			c *ReadConfig,
			h *content.Hash,
		) error {
			return cfg.Scale.Hash(ctx, snap, h, scalesOf(c)...)
		},
		HashedTables: scale.HashedTables(),
		UpgradeEntry: fitRead,
		MigrateEntry: func(
			ctx context.Context,
			tx gorp.Tx,
			old msgpack.EncodedJSON,
			c *ReadConfig,
		) error {
			if err := restoreTimeEntry(ctx, tx, old, c); err != nil {
				return err
			}
			return reconcileTime(ctx, tx, c)
		},
		ImportEntry:   importRead(cfg),
		ValidateEntry: validateReadConfig,
		ValidateSave:  validateSavedRead,
	}
}

// Close closes the service and releases the resources it holds. Close is not safe
// to call concurrently with any other service methods.
func (s *Service) Close() error { return s.closer.Close() }

// Stores returns the config stores the service owns, for registry assembly.
func (s *Service) Stores() []config.Store {
	return []config.Store{s.Read, s.Write, s.Scan}
}

// validateReadConfig skips the stream rate rule under array sampling, which reads at
// the sample rate alone.
func validateReadConfig(c *ReadConfig) error {
	v := validate.New()
	v.Exec(c.Validate)
	if _, array := c.Sampling.Variant.(ArraySampling); !array {
		v.Ternary("stream_rate", c.StreamRate == 0, "must be greater than 0")
	}
	return v.Error()
}

// validateSavedRead checks no rate pair under array sampling, where the stream rate has
// no use and the Console hides it.
func validateSavedRead(c *ReadConfig) error {
	if _, array := c.Sampling.Variant.(ArraySampling); array {
		return nil
	}
	return c.ValidateSave()
}

// scalesOf returns the scale of each enabled channel of c that uses one.
func scalesOf(c *ReadConfig) []scale.Key {
	return lo.FilterMap(c.Channels, func(ch ReadChannel, _ int) (scale.Key, bool) {
		if ch.Disabled || ch.Scale == nil {
			return scale.Key{}, false
		}
		return *ch.Scale, true
	})
}

func readRates(c *ReadConfig) []*telem.Rate {
	return []*telem.Rate{&c.SampleRate, &c.StreamRate}
}

func scanRates(c *ScanConfig) []*telem.Rate {
	return []*telem.Rate{&c.Rate}
}
