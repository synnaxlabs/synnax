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
	"io"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/versions"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/versions/legacy"
	v2 "github.com/synnaxlabs/synnax/pkg/service/ethercat/versions/v2"
	v3 "github.com/synnaxlabs/synnax/pkg/service/ethercat/versions/v3"
	v4 "github.com/synnaxlabs/synnax/pkg/service/ethercat/versions/v4"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	xconfig "github.com/synnaxlabs/x/config"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/service"
	"github.com/synnaxlabs/x/telem"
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
	// Legacy holds the slaves that open moves into the master and slave tables, before
	// the config stores open. Nil leaves the legacy slaves in place.
	//
	// [OPTIONAL]
	Legacy *device.Service
	// Channel names the record of each scale that an old config held for a channel. A
	// record takes the name of its task when Channel is nil.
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
	v.Ternary("channel", c.Legacy != nil && c.Channel == nil, "must be set with legacy")
	v.NotNil("scale", c.Scale)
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
	Read *config.Service[ReadConfig, *ReadConfig]
	// Write stores ethercat_write task configuration records.
	Write *config.Service[WriteConfig, *WriteConfig]
	// Scan stores ethercat_scan task configuration records.
	Scan     *config.Service[ScanConfig, *ScanConfig]
	scales   *scale.Service
	channels *channel.Service
	closer   xio.MultiCloser
}

// ScanTaskType is the type of the task that finds EtherCAT masters and slaves.
const ScanTaskType = "ethercat_scan"

// danglingSlaves clears each config reference to a slave that did not move into the
// typed slave table, such as a dropped device.
const danglingSlaves = "v63_ethercat_config_dangling_slaves"

// OpenService opens the EtherCAT service with the provided configuration. If error is
// nil, the service is ready for use and must be closed by calling Close to prevent
// resource leaks.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (s *Service, err error) {
	cfg, err := xconfig.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	s = &Service{scales: cfg.Scale, channels: cfg.Channel}
	cleanup, ok := service.NewOpener(ctx, &s.closer)
	defer func() { err = cleanup(err) }()
	if s.Masters, err = master.OpenService(ctx, hardware.Config{
		DB:              cfg.DB,
		Status:          cfg.Status,
		Signals:         cfg.Signals,
		Instrumentation: cfg.Instrumentation,
	}); !ok(err, s.Masters) {
		return nil, err
	}
	if s.Slaves, err = slave.OpenService(ctx, hardware.Config{
		DB:              cfg.DB,
		Status:          cfg.Status,
		Signals:         cfg.Signals,
		Instrumentation: cfg.Instrumentation,
	}); !ok(err, s.Slaves) {
		return nil, err
	}
	s.Masters.OnProjectSet(s.Slaves.FollowMaster)
	if cfg.Legacy != nil {
		if err = s.cutover(ctx, cfg); !ok(err, nil) {
			return nil, err
		}
	}
	if err = s.openTasks(ctx, cfg, ok); !ok(err, nil) {
		return nil, err
	}
	return s, nil
}

// cutover moves the legacy slaves into the master and slave tables. It first brings the
// stored configs to the shape that the move reads.
func (s *Service) cutover(ctx context.Context, cfg ServiceConfig) error {
	for ns, migrations := range configsBeforeFill(cfg.Legacy) {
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
		Namespace:       "ethercat_cutover",
		Migrations:      []gorp.Migration{s.legacyMigration(cfg)},
	})
}

// openTasks opens the config store of each task type of s. It gives each to ok, the
// callback of the opener of s, and stops at the first that ok refuses.
func (s *Service) openTasks(
	ctx context.Context,
	cfg ServiceConfig,
	ok func(error, io.Closer) bool,
) (err error) {
	if s.Read, err = config.OpenService(ctx, s.readServiceConfig(cfg)); !ok(
		err, s.Read,
	) {
		return err
	}
	if s.Write, err = config.OpenService(ctx, s.writeServiceConfig(cfg)); !ok(
		err, s.Write,
	) {
		return err
	}
	if s.Scan, err = config.OpenService(ctx, scanServiceConfig(cfg)); !ok(
		err, s.Scan,
	) {
		return err
	}
	return nil
}

func (s *Service) readServiceConfig(
	cfg ServiceConfig,
) config.ServiceConfig[ReadConfig, *ReadConfig] {
	slaves := slavesOf(s.Slaves)
	return config.ServiceConfig[ReadConfig, *ReadConfig]{
		DB:         cfg.DB,
		References: readConfigReferences(),
		Points:     readPoints,
		Placement: &config.Placement[*ReadConfig]{
			Place: placer{s}.read, Beside: placer{s}.beside,
		},
		Slots:           s.readSlots,
		Instrumentation: cfg.Instrumentation,
		Type:            "ethercat_read",
		Rates:           readRates,
		LegacyVersion:   legacy.LastVersion,
		Ladder:          versions.ReadConfigLadder,
		Legacy:          &legacy.Read,
		Migrations: []gorp.Migration{
			v2.NewReadMigration(legacySlavesOf(cfg.Legacy)),
			v3.ReadMigration,
			v4.StageScalesMigration,
			v4.ReadMigration,
			gorp.DanglingMigration(danglingSlaves),
			readSamplesMigration,
		},
		SetEntryKey:    (*ReadConfig).SetKey,
		PatchEntry:     (*ReadConfig).Patch,
		HashEntry:      (*ReadConfig).HashContent,
		HashReferences: s.hashRead,
		HashedTables:   append(hashedTables(), scale.HashedTables()...),
		ResolveEntry: func(
			ctx context.Context,
			snap gorp.Snapshot,
			name string,
			_, c *ReadConfig,
		) (func(context.Context, gorp.Tx) error, error) {
			if err := v4.ResolveReadConfig(ctx, snap, slaves, c); err != nil {
				return nil, err
			}
			return s.liftScales(ctx, snap, cfg.Instrumentation, name, c)
		},
		UpgradeEntry: fitRead,
		ValidateSave: (*ReadConfig).ValidateSave,
		ValidateEntry: func(c *ReadConfig) error {
			v := validate.New()
			v.Exec(c.Validate)
			v.Ternary("stream_rate", c.StreamRate == 0, "must be greater than 0")
			return v.Error()
		},
	}
}

func (s *Service) writeServiceConfig(
	cfg ServiceConfig,
) config.ServiceConfig[WriteConfig, *WriteConfig] {
	slaves := slavesOf(s.Slaves)
	return config.ServiceConfig[WriteConfig, *WriteConfig]{
		DB:         cfg.DB,
		References: writeConfigReferences(),
		Points:     writePoints,
		Placement: &config.Placement[*WriteConfig]{
			Place:   placer{s}.write,
			Beside:  placer{s}.beside,
			Sharing: config.NotShared,
		},
		Slots:           s.writeSlots,
		Instrumentation: cfg.Instrumentation,
		Type:            "ethercat_write",
		Rates:           writeRates,
		LegacyVersion:   legacy.LastVersion,
		Ladder:          versions.WriteConfigLadder,
		Legacy:          &legacy.Write,
		Migrations: []gorp.Migration{
			v2.NewWriteMigration(legacySlavesOf(cfg.Legacy)),
			v3.WriteMigration,
			v4.WriteMigration,
			gorp.DanglingMigration(danglingSlaves),
		},
		SetEntryKey:    (*WriteConfig).SetKey,
		PatchEntry:     (*WriteConfig).Patch,
		HashEntry:      (*WriteConfig).HashContent,
		HashReferences: s.hashWrite,
		HashedTables:   hashedTables(),
		ResolveEntry: func(
			ctx context.Context,
			snap gorp.Snapshot,
			_ string,
			_, c *WriteConfig,
		) (func(context.Context, gorp.Tx) error, error) {
			return nil, v4.ResolveWriteConfig(ctx, snap, slaves, c)
		},
		ValidateEntry: (*WriteConfig).Validate,
	}
}

func scanServiceConfig(
	cfg ServiceConfig,
) config.ServiceConfig[ScanConfig, *ScanConfig] {
	return config.ServiceConfig[ScanConfig, *ScanConfig]{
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
	}
}

// Close closes the service and releases the resources it holds. Close is not safe
// to call concurrently with any other service methods.
func (s *Service) Close() error { return s.closer.Close() }

// Stores returns the config stores the service owns, for registry assembly.
func (s *Service) Stores() []config.Store {
	return []config.Store{s.Read, s.Write, s.Scan}
}

// slavesOf reads the PDO entries that the scan of each slave found.
func slavesOf(svc *slave.Service) v2.Slaves[slave.Key] {
	return func(
		ctx context.Context,
		snap gorp.Snapshot,
		keys []slave.Key,
	) (map[slave.Key]v2.Slave, error) {
		var found []slave.Slave
		if err := svc.NewRetrieve().
			Where(slave.MatchKeys(keys...)).
			SkipMissingKeys().
			Entries(&found).
			Exec(ctx, snap); err != nil {
			return nil, err
		}
		slaves := make(map[slave.Key]v2.Slave, len(found))
		for _, s := range found {
			slaves[s.Key] = v2.Slave{
				Inputs: lo.Map(s.PDOs.Inputs, func(e slave.InputEntry, _ int) v2.Entry {
					return entry(e.PDOEntry)
				}),
				Outputs: lo.Map(
					s.PDOs.Outputs,
					func(e slave.OutputEntry, _ int) v2.Entry { return entry(e.PDOEntry) },
				),
			}
		}
		return slaves, nil
	}
}

func entry(e slave.PDOEntry) v2.Entry {
	return v2.Entry{
		Name:     e.Name,
		Index:    e.Index,
		SubIndex: e.SubIndex,
		DataType: e.DataType,
	}
}

func readRates(c *ReadConfig) []*telem.Rate {
	return []*telem.Rate{&c.SampleRate, &c.StreamRate}
}

func writeRates(c *WriteConfig) []*telem.Rate {
	return []*telem.Rate{&c.StateRate, &c.ExecutionRate}
}

func scanRates(c *ScanConfig) []*telem.Rate {
	return []*telem.Rate{&c.Rate}
}
