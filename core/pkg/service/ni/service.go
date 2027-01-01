// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package ni stores the NI chassis, devices, and task configs that the Driver uses to
// run NI-DAQmx tasks. It also moves legacy NI devices into its own tables.
package ni

import (
	"context"
	"io"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	legacydevice "github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	"github.com/synnaxlabs/synnax/pkg/service/ni/device"
	"github.com/synnaxlabs/synnax/pkg/service/ni/versions"
	"github.com/synnaxlabs/synnax/pkg/service/ni/versions/legacy"
	v3 "github.com/synnaxlabs/synnax/pkg/service/ni/versions/v3"
	v4 "github.com/synnaxlabs/synnax/pkg/service/ni/versions/v4"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	taskversions "github.com/synnaxlabs/synnax/pkg/service/task/versions"
	xconfig "github.com/synnaxlabs/x/config"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/service"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for opening the NI service.
type ServiceConfig struct {
	// DB is the database config records, chassis, and devices are stored in.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Status stores the status of each chassis and device.
	//
	// [REQUIRED]
	Status *status.Service
	// Signals publishes chassis and device changes.
	//
	// [OPTIONAL]
	Signals *signals.Provider
	// Legacy holds the devices that open moves into the chassis and device tables,
	// before the config migrations run. Nil leaves the legacy devices in place.
	//
	// [OPTIONAL]
	Legacy *legacydevice.Service
	// Channel names the record of each scale that an old config held for a channel. A
	// record takes the name of its task when Channel is nil.
	//
	// [REQUIRED] when Legacy is set.
	Channel *channel.Service
	// Scale stores the scales that analog and counter inputs and analog outputs use.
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

// Service owns the NI chassis, devices, and stored configuration records of the NI task
// types.
type Service struct {
	// Chassis stores NI chassis.
	Chassis *chassis.Service
	// Devices stores NI devices.
	Devices *device.Service
	// AnalogRead stores ni_analog_read task configuration records.
	AnalogRead *config.Service[AnalogReadConfig, *AnalogReadConfig]
	// AnalogWrite stores ni_analog_write task configuration records.
	AnalogWrite *config.Service[AnalogWriteConfig, *AnalogWriteConfig]
	// CounterRead stores ni_counter_read task configuration records.
	CounterRead *config.Service[CounterReadConfig, *CounterReadConfig]
	// DigitalRead stores ni_digital_read task configuration records.
	DigitalRead *config.Service[DigitalReadConfig, *DigitalReadConfig]
	// DigitalWrite stores ni_digital_write task configuration records.
	DigitalWrite *config.Service[DigitalWriteConfig, *DigitalWriteConfig]
	// Scanner stores ni_scanner task configuration records.
	Scanner  *config.Service[ScanConfig, *ScanConfig]
	scales   *scale.Service
	channels *channel.Service
	closer   xio.MultiCloser
}

// danglingDevices clears each config reference to a device that did not move into the
// typed device table, such as a dropped device.
const danglingDevices = "v63_ni_config_dangling_devices"

// OpenService opens the NI service with the provided configuration. If error is nil,
// the service is ready for use and must be closed by calling Close to prevent resource
// leaks.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (s *Service, err error) {
	cfg, err := xconfig.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	s = &Service{scales: cfg.Scale, channels: cfg.Channel}
	cleanup, ok := service.NewOpener(ctx, &s.closer)
	defer func() { err = cleanup(err) }()
	if s.Chassis, err = chassis.OpenService(ctx, hardware.Config{
		DB:              cfg.DB,
		Status:          cfg.Status,
		Signals:         cfg.Signals,
		Instrumentation: cfg.Instrumentation,
	}); !ok(err, s.Chassis) {
		return nil, err
	}
	if s.Devices, err = device.OpenService(ctx, hardware.Config{
		DB:              cfg.DB,
		Status:          cfg.Status,
		Signals:         cfg.Signals,
		Instrumentation: cfg.Instrumentation,
	}); !ok(err, s.Devices) {
		return nil, err
	}
	s.Chassis.OnProjectSet(s.Devices.FollowChassis)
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

// cutover moves the legacy devices into the chassis and device tables. It first brings
// the stored configs to the shape that the move reads.
func (s *Service) cutover(ctx context.Context, cfg ServiceConfig) error {
	for ns, migrations := range configsBeforeFill() {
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
		Namespace:       "ni_cutover",
		Migrations: []gorp.Migration{
			s.legacyMigration(cfg.Legacy, cfg.Status),
		},
	})
}

// openTasks opens the config store of each task type of s. It gives each to ok, the
// callback of the opener of s, and stops at the first that ok refuses.
func (s *Service) openTasks(
	ctx context.Context,
	cfg ServiceConfig,
	ok func(error, io.Closer) bool,
) (err error) {
	if s.AnalogRead, err = config.OpenService(
		ctx, s.analogReadServiceConfig(cfg),
	); !ok(err, s.AnalogRead) {
		return err
	}
	if s.AnalogWrite, err = config.OpenService(
		ctx, s.analogWriteServiceConfig(cfg),
	); !ok(err, s.AnalogWrite) {
		return err
	}
	if s.CounterRead, err = config.OpenService(
		ctx, s.counterReadServiceConfig(cfg),
	); !ok(err, s.CounterRead) {
		return err
	}
	if s.DigitalRead, err = config.OpenService(
		ctx, s.digitalReadServiceConfig(cfg),
	); !ok(err, s.DigitalRead) {
		return err
	}
	if s.DigitalWrite, err = config.OpenService(
		ctx, s.digitalWriteServiceConfig(cfg),
	); !ok(err, s.DigitalWrite) {
		return err
	}
	if s.Scanner, err = config.OpenService(
		ctx, scanServiceConfig(cfg),
	); !ok(err, s.Scanner) {
		return err
	}
	return nil
}

// analogReadServiceConfig returns the config of the store of analog read tasks.
func (s *Service) analogReadServiceConfig(
	cfg ServiceConfig,
) config.ServiceConfig[AnalogReadConfig, *AnalogReadConfig] {
	return config.ServiceConfig[AnalogReadConfig, *AnalogReadConfig]{
		DB:         cfg.DB,
		References: analogReadConfigReferences(),
		Migrations: []gorp.Migration{
			v3.AnalogReadMigration,
			v4.StageAnalogScalesMigration,
			v4.AnalogReadMigration,
			gorp.DanglingMigration(danglingDevices),
			analogReadSamplesMigration,
		},
		Points: analogReadPoints,
		Placement: &config.Placement[*AnalogReadConfig]{
			Place:   placer{s}.analogRead,
			Beside:  placer{s}.beside,
			Sharing: config.SharedAcrossTasks,
		},
		Slots:           s.analogReadSlots,
		Instrumentation: cfg.Instrumentation,
		Type:            "ni_analog_read",
		Rates:           analogReadRates,
		LegacyVersion:   legacy.LastVersion,
		Ladder:          versions.AnalogReadConfigLadder,
		Legacy:          &legacy.AnalogRead,
		SetEntryKey:     (*AnalogReadConfig).SetKey,
		PatchEntry:      (*AnalogReadConfig).Patch,
		HashEntry:       (*AnalogReadConfig).HashContent,
		HashReferences: s.hashScales(
			hashDevices(
				s.Devices,
				func(c *AnalogReadConfig) []AIChannel { return c.Channels },
				func(ch AIChannel) (*device.Key, bool) {
					return aiDevice(ch), aiDisabled(ch)
				},
			),
			scaledAnalogInputs,
		),
		HashedTables: append(device.HashedTables(), scale.HashedTables()...),
		CheckUnits:   s.scales.CheckUnitsOf(scaledAnalogInputs),
		ResolveEntry: func(
			ctx context.Context,
			snap gorp.Snapshot,
			name string,
			_, c *AnalogReadConfig,
		) (func(context.Context, gorp.Tx) error, error) {
			list := c.Inline
			c.Inline = nil
			return s.liftScales(
				ctx, snap, cfg.Instrumentation, name, list, analogInputs(c),
			)
		},
		UpgradeEntry:  fitAnalogRead,
		ValidateSave:  (*AnalogReadConfig).ValidateSave,
		ValidateEntry: validateAnalogRead,
	}
}

func validateAnalogRead(c *AnalogReadConfig) error {
	v := validate.New()
	v.Exec(c.Validate)
	v.Ternary("stream_rate", c.StreamRate == 0, "must be greater than 0")
	return v.Error()
}

// analogWriteServiceConfig returns the config of the store of analog write tasks.
func (s *Service) analogWriteServiceConfig(
	cfg ServiceConfig,
) config.ServiceConfig[AnalogWriteConfig, *AnalogWriteConfig] {
	return config.ServiceConfig[AnalogWriteConfig, *AnalogWriteConfig]{
		DB:         cfg.DB,
		References: analogWriteConfigReferences(),
		Migrations: []gorp.Migration{
			v3.AnalogWriteMigration,
			v4.StageOutputScalesMigration,
			v4.AnalogWriteMigration,
			gorp.DanglingMigration(danglingDevices),
		},
		Points: analogWritePoints,
		Placement: &config.Placement[*AnalogWriteConfig]{
			Place:   placer{s}.analogWrite,
			Beside:  placer{s}.beside,
			Sharing: config.NotShared,
		},
		Slots:           s.analogWriteSlots,
		Instrumentation: cfg.Instrumentation,
		Type:            "ni_analog_write",
		Rates:           analogWriteRates,
		LegacyVersion:   legacy.LastVersion,
		Ladder:          versions.AnalogWriteConfigLadder,
		Legacy:          &legacy.AnalogWrite,
		SetEntryKey:     (*AnalogWriteConfig).SetKey,
		PatchEntry:      (*AnalogWriteConfig).Patch,
		HashEntry:       (*AnalogWriteConfig).HashContent,
		HashReferences: s.hashScales(
			hashDevices(
				s.Devices,
				func(c *AnalogWriteConfig) []AOChannel { return c.Channels },
				func(ch AOChannel) (*device.Key, bool) {
					base := ch.Base()
					return base.Device, base.Disabled
				},
			),
			scaledAnalogOutputs,
		),
		HashedTables: append(device.HashedTables(), scale.HashedTables()...),
		CheckUnits:   s.scales.CheckUnitsOf(scaledAnalogOutputs),
		ResolveEntry: func(
			ctx context.Context,
			snap gorp.Snapshot,
			name string,
			_, c *AnalogWriteConfig,
		) (func(context.Context, gorp.Tx) error, error) {
			list := c.Inline
			c.Inline = nil
			return s.liftScales(
				ctx, snap, cfg.Instrumentation, name, list, analogOutputs(c),
			)
		},
		ImportEntry: taskversions.ImportReplaced(
			cfg.Status, cfg.Instrumentation, analogOutputsOf, disableAnalogOutput,
		),
		ValidateEntry: (*AnalogWriteConfig).Validate,
	}
}

// counterReadServiceConfig returns the config of the store of counter read tasks.
func (s *Service) counterReadServiceConfig(
	cfg ServiceConfig,
) config.ServiceConfig[CounterReadConfig, *CounterReadConfig] {
	return config.ServiceConfig[CounterReadConfig, *CounterReadConfig]{
		DB:         cfg.DB,
		References: counterReadConfigReferences(),
		Migrations: []gorp.Migration{
			v3.CounterReadMigration,
			v4.StageCounterScalesMigration,
			v4.CounterReadMigration,
			gorp.DanglingMigration(danglingDevices),
			counterReadSamplesMigration,
		},
		Points: counterReadPoints,
		Placement: &config.Placement[*CounterReadConfig]{
			Place:   placer{s}.counterRead,
			Beside:  placer{s}.beside,
			Sharing: config.SharedAcrossTasks,
		},
		Slots:           s.counterReadSlots,
		Instrumentation: cfg.Instrumentation,
		Type:            "ni_counter_read",
		Rates:           counterReadRates,
		LegacyVersion:   legacy.LastVersion,
		Ladder:          versions.CounterReadConfigLadder,
		Legacy:          &legacy.CounterRead,
		SetEntryKey:     (*CounterReadConfig).SetKey,
		PatchEntry:      (*CounterReadConfig).Patch,
		HashEntry:       (*CounterReadConfig).HashContent,
		HashReferences: s.hashScales(
			hashDevices(
				s.Devices,
				func(c *CounterReadConfig) []CIChannel { return c.Channels },
				func(ch CIChannel) (*device.Key, bool) {
					base := ch.Base()
					return base.Device, base.Disabled
				},
			),
			scaledCounterInputs,
		),
		HashedTables: append(device.HashedTables(), scale.HashedTables()...),
		CheckUnits:   s.scales.CheckUnitsOf(scaledCounterInputs),
		ResolveEntry: func(
			ctx context.Context,
			snap gorp.Snapshot,
			name string,
			_, c *CounterReadConfig,
		) (func(context.Context, gorp.Tx) error, error) {
			list := c.Inline
			c.Inline = nil
			return s.liftScales(
				ctx, snap, cfg.Instrumentation, name, list, counterInputs(c),
			)
		},
		UpgradeEntry:  fitCounterRead,
		ValidateSave:  (*CounterReadConfig).ValidateSave,
		ValidateEntry: validateCounterRead,
	}
}

func validateCounterRead(c *CounterReadConfig) error {
	v := validate.New()
	v.Exec(c.Validate)
	v.Ternary("stream_rate", c.StreamRate == 0, "must be greater than 0")
	return v.Error()
}

// digitalReadServiceConfig returns the config of the store of digital read tasks, whose
// devices the service devices holds.
func (s *Service) digitalReadServiceConfig(
	cfg ServiceConfig,
) config.ServiceConfig[DigitalReadConfig, *DigitalReadConfig] {
	return config.ServiceConfig[DigitalReadConfig, *DigitalReadConfig]{
		DB:         cfg.DB,
		References: digitalReadConfigReferences(),
		Migrations: []gorp.Migration{
			v3.DigitalReadMigration,
			v4.DigitalReadMigration,
			gorp.DanglingMigration(danglingDevices),
			digitalReadSamplesMigration,
		},
		Points: digitalReadPoints,
		Placement: &config.Placement[*DigitalReadConfig]{
			Place:   placer{s}.digitalRead,
			Beside:  placer{s}.beside,
			Sharing: config.SharedAcrossTasks,
		},
		Slots:           s.digitalReadSlots,
		Instrumentation: cfg.Instrumentation,
		Type:            "ni_digital_read",
		Rates:           digitalReadRates,
		LegacyVersion:   legacy.LastVersion,
		Ladder:          versions.DigitalReadConfigLadder,
		Legacy:          &legacy.Digital,
		SetEntryKey:     (*DigitalReadConfig).SetKey,
		PatchEntry:      (*DigitalReadConfig).Patch,
		HashEntry:       (*DigitalReadConfig).HashContent,
		HashReferences: hashDevices(
			s.Devices,
			func(c *DigitalReadConfig) []DIChannel { return c.Channels },
			func(ch DIChannel) (*device.Key, bool) {
				return ch.Device, ch.Disabled
			},
		),
		HashedTables: device.HashedTables(),
		UpgradeEntry: fitDigitalRead,
		ValidateSave: (*DigitalReadConfig).ValidateSave,
		ValidateEntry: func(c *DigitalReadConfig) error {
			v := validate.New()
			v.Exec(c.Validate)
			v.Ternary("stream_rate", c.StreamRate == 0, "must be greater than 0")
			return v.Error()
		},
	}
}

// digitalWriteServiceConfig returns the config of the store of digital write tasks,
// whose devices the service devices holds.
func (s *Service) digitalWriteServiceConfig(
	cfg ServiceConfig,
) config.ServiceConfig[DigitalWriteConfig, *DigitalWriteConfig] {
	return config.ServiceConfig[DigitalWriteConfig, *DigitalWriteConfig]{
		DB:         cfg.DB,
		References: digitalWriteConfigReferences(),
		Migrations: []gorp.Migration{
			v3.DigitalWriteMigration,
			v4.DigitalWriteMigration,
			gorp.DanglingMigration(danglingDevices),
		},
		Points: digitalWritePoints,
		Placement: &config.Placement[*DigitalWriteConfig]{
			Place:   placer{s}.digitalWrite,
			Beside:  placer{s}.beside,
			Sharing: config.NotShared,
		},
		Slots:           s.digitalWriteSlots,
		Instrumentation: cfg.Instrumentation,
		Type:            "ni_digital_write",
		Rates:           digitalWriteRates,
		LegacyVersion:   legacy.LastVersion,
		Ladder:          versions.DigitalWriteConfigLadder,
		Legacy:          &legacy.Digital,
		SetEntryKey:     (*DigitalWriteConfig).SetKey,
		PatchEntry:      (*DigitalWriteConfig).Patch,
		HashEntry:       (*DigitalWriteConfig).HashContent,
		HashReferences: hashDevices(
			s.Devices,
			func(c *DigitalWriteConfig) []DOChannel { return c.Channels },
			func(ch DOChannel) (*device.Key, bool) {
				return ch.Device, ch.Disabled
			},
		),
		HashedTables: device.HashedTables(),
		ImportEntry: taskversions.ImportReplaced(
			cfg.Status, cfg.Instrumentation, digitalOutputsOf,
			func(c *DigitalWriteConfig, i int) { c.Channels[i].Disabled = true },
		),
		ValidateEntry: (*DigitalWriteConfig).Validate,
	}
}

// scanServiceConfig returns the config of the store of scan tasks.
func scanServiceConfig(
	cfg ServiceConfig,
) config.ServiceConfig[ScanConfig, *ScanConfig] {
	return config.ServiceConfig[ScanConfig, *ScanConfig]{
		DB:              cfg.DB,
		Instrumentation: cfg.Instrumentation,
		Type:            "ni_scanner",
		Rates:           scanRates,
		LegacyVersion:   legacy.LastVersion,
		Ladder:          versions.ScanConfigLadder,
		Legacy:          &legacy.Scanner,
		Migrations:      []gorp.Migration{v3.ScanMigration},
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
	return []config.Store{
		s.AnalogRead,
		s.AnalogWrite,
		s.CounterRead,
		s.DigitalRead,
		s.DigitalWrite,
		s.Scanner,
	}
}

func analogReadRates(c *AnalogReadConfig) []*telem.Rate {
	return []*telem.Rate{&c.SampleRate, &c.StreamRate}
}

func counterReadRates(c *CounterReadConfig) []*telem.Rate {
	return []*telem.Rate{&c.SampleRate, &c.StreamRate}
}

func digitalReadRates(c *DigitalReadConfig) []*telem.Rate {
	return []*telem.Rate{&c.SampleRate, &c.StreamRate}
}

func analogWriteRates(c *AnalogWriteConfig) []*telem.Rate {
	return []*telem.Rate{&c.StateRate, &c.ExecutionRate}
}

func digitalWriteRates(c *DigitalWriteConfig) []*telem.Rate {
	return []*telem.Rate{&c.StateRate, &c.ExecutionRate}
}

func scanRates(c *ScanConfig) []*telem.Rate {
	return []*telem.Rate{&c.Rate}
}
