// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package labjack stores the LabJack devices and task configs that the Driver uses to
// run LabJack tasks.
package labjack

import (
	"context"
	"encoding/json/v2"
	"io"
	"strconv"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/versions"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/versions/legacy"
	v3 "github.com/synnaxlabs/synnax/pkg/service/labjack/versions/v3"
	v4 "github.com/synnaxlabs/synnax/pkg/service/labjack/versions/v4"
	legacydevice "github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	xconfig "github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/encoding/msgpack"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/service"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// ServiceConfig is the configuration for opening the LabJack service.
type ServiceConfig struct {
	// DB is the database config records and devices are stored in.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Status stores the status of each device.
	//
	// [REQUIRED]
	Status *status.Service
	// Signals publishes device changes.
	//
	// [OPTIONAL]
	Signals *signals.Provider
	// Legacy holds the devices that open moves into the device table, before the config
	// migrations run. Nil leaves the legacy devices in place.
	//
	// [OPTIONAL]
	Legacy *legacydevice.Service
	// Channel checks that the channels of each legacy device still exist.
	//
	// [REQUIRED] when Legacy is set.
	Channel *channel.Service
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
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	return c
}

// Validate implements xconfig.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("status", c.Status)
	v.Ternary("channel", c.Legacy != nil && c.Channel == nil, "must be set with legacy")
	return v.Error()
}

// Service owns the LabJack devices and the stored configuration records of the LabJack
// task types.
type Service struct {
	// Devices stores LabJack devices.
	Devices *device.Service
	// Read stores labjack_read task configuration records.
	Read *config.Service[ReadConfig, *ReadConfig]
	// Write stores labjack_write task configuration records.
	Write *config.Service[WriteConfig, *WriteConfig]
	// Scan stores labjack_scan task configuration records.
	Scan   *config.Service[ScanConfig, *ScanConfig]
	closer xio.MultiCloser
}

// OpenService opens the LabJack service with the provided configuration. If error is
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
	if s.Devices, err = device.OpenService(ctx, hardware.Config{
		DB:              cfg.DB,
		Status:          cfg.Status,
		Signals:         cfg.Signals,
		Instrumentation: cfg.Instrumentation,
	}); !ok(err, s.Devices) {
		return nil, err
	}
	if cfg.Legacy != nil {
		if err = gorp.Migrate(ctx, gorp.MigrateConfig{
			Instrumentation: cfg.Instrumentation,
			DB:              cfg.DB,
			Namespace:       "labjack_cutover",
			Migrations: []gorp.Migration{
				s.legacyMigration(cfg.Legacy, cfg.Status, cfg.Channel),
			},
		}); !ok(err, nil) {
			return nil, err
		}
	}
	if err = s.openTasks(ctx, cfg, ok); !ok(err, nil) {
		return nil, err
	}
	return s, nil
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
	if s.Write, err = config.OpenService(ctx, writeServiceConfig(cfg)); !ok(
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
	ladder := versions.ReadConfigLadder
	ladder.Decode = func(
		ctx context.Context,
		version imex.Version,
		data msgpack.EncodedJSON,
		opts ...json.Options,
	) (ReadConfig, error) {
		ctx = v4.WithFitDeferred(ctx)
		return versions.ReadConfigLadder.Decode(ctx, version, data, opts...)
	}
	return config.ServiceConfig[ReadConfig, *ReadConfig]{
		DB:              cfg.DB,
		References:      readConfigReferences(),
		Points:          readPoints,
		Instrumentation: cfg.Instrumentation,
		Type:            "labjack_read",
		Rates:           readRates,
		LegacyVersion:   legacy.LastVersion,
		Ladder:          ladder,
		Legacy:          &legacy.Read,
		Migrations: []gorp.Migration{
			v3.ReadMigration,
			v3.ReadReconcileMigration,
			v4.NewReadMigration(func(tx gorp.Tx) v4.Models {
				return s.models(tx)
			}),
			gorp.DanglingMigration("v63_labjack_read_dangling_devices"),
			readSamplesMigration,
		},
		SetEntryKey:  (*ReadConfig).SetKey,
		PatchEntry:   (*ReadConfig).Patch,
		HashEntry:    (*ReadConfig).HashContent,
		ResolveEntry: s.resolveRead,
		UpgradeEntry: fitRead,
		ReconcileEntry: func(ctx context.Context, tx gorp.Tx, c *ReadConfig) error {
			return s.reconcileRead(ctx, tx, cfg.Instrumentation, c)
		},
		ValidateEntry: validateRead,
	}
}

// resolveRead checks the rates and the ranges of c against the model of its device.
func (s *Service) resolveRead(
	ctx context.Context,
	snap gorp.Snapshot,
	_ string,
	_, c *ReadConfig,
) (func(context.Context, gorp.Tx) error, error) {
	model, _, err := s.modelOf(ctx, snap, c.Device)
	if err != nil {
		return nil, err
	}
	v := validate.New()
	v.MaxSamplesPerRead(
		"sample_rate",
		float64(c.SampleRate),
		float64(c.StreamRate),
		readRegisters(*c, model),
		nil,
		config.SamplesPerReadLimit,
		"must be at most 100,000,000 times the stream rate, divided by "+
			"the number of registers that the enabled channels read, or "+
			"by 1 when there are none",
	)
	v.Exec(func() error { return validateRanges(model, *c) })
	return nil, v.Error()
}

// reconcileRead fits the channels of c to the model of its device, and logs each change
// to ins.
func (s *Service) reconcileRead(
	ctx context.Context,
	tx gorp.Tx,
	ins alamos.Instrumentation,
	c *ReadConfig,
) error {
	v4.ReconcileReadChannels(c.Channels)
	losses, err := v4.FitReadConfig(ctx, c, s.models(tx))
	if err != nil {
		return err
	}
	dev := zap.Skip()
	if c.Device != nil {
		dev = zap.Stringer("device", c.Device)
	}
	for _, loss := range losses {
		ins.L.Warn(
			"changed an imported LabJack read channel to fit the model "+
				"of its device",
			dev,
			zap.String("channel", loss.Channel),
			zap.String("change", loss.Message),
		)
	}
	return nil
}

func validateRead(c *ReadConfig) error {
	v := validate.New()
	v.Exec(c.Validate)
	v.Ternary("stream_rate", c.StreamRate == 0, "must be greater than 0")
	for i, ch := range c.Channels {
		v.Exec(func() error {
			return validate.PathedError(
				validateNegChan(ch),
				"channels", strconv.Itoa(i), "neg_chan",
			)
		})
	}
	return v.Error()
}

func writeServiceConfig(
	cfg ServiceConfig,
) config.ServiceConfig[WriteConfig, *WriteConfig] {
	return config.ServiceConfig[WriteConfig, *WriteConfig]{
		DB:              cfg.DB,
		References:      writeConfigReferences(),
		Points:          writePoints,
		Instrumentation: cfg.Instrumentation,
		Type:            "labjack_write",
		Rates:           writeRates,
		LegacyVersion:   legacy.LastVersion,
		Ladder:          versions.WriteConfigLadder,
		Legacy:          &legacy.Write,
		Migrations: []gorp.Migration{
			v4.WriteMigration,
			gorp.DanglingMigration("v63_labjack_write_dangling_devices"),
		},
		SetEntryKey:   (*WriteConfig).SetKey,
		PatchEntry:    (*WriteConfig).Patch,
		HashEntry:     (*WriteConfig).HashContent,
		ValidateEntry: (*WriteConfig).Validate,
	}
}

func scanServiceConfig(
	cfg ServiceConfig,
) config.ServiceConfig[ScanConfig, *ScanConfig] {
	return config.ServiceConfig[ScanConfig, *ScanConfig]{
		DB:              cfg.DB,
		Instrumentation: cfg.Instrumentation,
		Type:            "labjack_scan",
		Rates:           scanRates,
		LegacyVersion:   legacy.LastVersion,
		Ladder:          versions.ScanConfigLadder,
		Legacy:          &legacy.Scan,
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
	return []config.Store{s.Read, s.Write, s.Scan}
}

// validateNegChan rejects a negative channel that is not the pair of its channel's
// port.
func validateNegChan(ch ReadChannel) error {
	var (
		port string
		neg  *uint16
	)
	switch c := ch.Variant.(type) {
	case AnalogReadChannel:
		port, neg = c.Port, c.NegChan
	case ThermocoupleReadChannel:
		port, neg = c.Port, c.NegChan
	}
	if neg == nil {
		return nil
	}
	pair, ok := v3.PairOf(port)
	if !ok {
		return validate.Errorf("%s has no differential pair", port)
	}
	if *neg != pair {
		return validate.Errorf("%s pairs only with AIN%d", port, pair)
	}
	return nil
}

func readRates(c *ReadConfig) []*telem.Rate {
	return []*telem.Rate{&c.SampleRate, &c.StreamRate}
}

func writeRates(c *WriteConfig) []*telem.Rate {
	return []*telem.Rate{&c.StateRate}
}

func scanRates(c *ScanConfig) []*telem.Rate {
	return []*telem.Rate{&c.Rate}
}
