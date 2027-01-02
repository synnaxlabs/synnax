// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package can stores CAN buses and the configs of the tasks that read and send ICD
// messages as the frames of a CAN bus.
package can

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/bus"
	canbus "github.com/synnaxlabs/synnax/pkg/service/can/bus"
	"github.com/synnaxlabs/synnax/pkg/service/can/versions"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	xconfig "github.com/synnaxlabs/x/config"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/service"
	"github.com/synnaxlabs/x/validate"
)

const (
	// deviceMake is the make of the legacy devices that the Driver reached on a CAN
	// bus.
	deviceMake = "can"
	// ScanTaskType is the type of the task that lists and tests the CAN interfaces of
	// the host of a Driver.
	ScanTaskType = "can_scan"
)

// ServiceConfig is the configuration for opening the CAN service.
type ServiceConfig struct {
	// DB is the database config records are stored in.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Channel holds the channels that config bindings read from and write to.
	//
	// [REQUIRED]
	Channel *channel.Service
	// ICD holds the ICDs whose messages configs read and send.
	//
	// [REQUIRED]
	ICD *icd.Service
	// Legacy holds the devices that open moves into the bus table. Nil leaves the
	// legacy devices in place.
	//
	// [OPTIONAL]
	Legacy *device.Service
	// Status stores the status of each bus.
	//
	// [REQUIRED]
	Status *status.Service
	// Signals publishes bus changes.
	//
	// [OPTIONAL]
	Signals *signals.Provider
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL]
	alamos.Instrumentation
}

var _ xconfig.Config[ServiceConfig] = ServiceConfig{}

// Override implements xconfig.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.DB = override.Nil(c.DB, other.DB)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.ICD = override.Nil(c.ICD, other.ICD)
	c.Legacy = override.Nil(c.Legacy, other.Legacy)
	c.Status = override.Nil(c.Status, other.Status)
	c.Signals = override.Nil(c.Signals, other.Signals)
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	return c
}

// Validate implements xconfig.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("channel", c.Channel)
	v.NotNil("icd", c.ICD)
	v.NotNil("status", c.Status)
	return v.Error()
}

// Service owns the CAN buses and the stored configuration records of the CAN task
// types.
type Service struct {
	// Service stores can_read and can_write task configuration records.
	*bus.Service[ReadConfig, WriteConfig, *ReadConfig, *WriteConfig]
	// Buses stores CAN buses.
	Buses *canbus.Service
	// Scan stores can_scan task configuration records.
	Scan   *config.Service[ScanConfig, *ScanConfig]
	closer xio.MultiCloser
}

// OpenService opens the CAN service with the provided configuration. If error is nil,
// the service is ready for use and must be closed by calling Close to prevent resource
// leaks.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (s *Service, err error) {
	cfg, err := xconfig.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	s = &Service{}
	cleanup, ok := service.NewOpener(ctx, &s.closer)
	defer func() { err = cleanup(err) }()
	if s.Buses, err = canbus.OpenService(ctx, hardware.Config{
		DB:              cfg.DB,
		Status:          cfg.Status,
		Signals:         cfg.Signals,
		Instrumentation: cfg.Instrumentation,
	}); !ok(err, s.Buses) {
		return nil, err
	}
	if cfg.Legacy != nil {
		if err = gorp.Migrate(ctx, gorp.MigrateConfig{
			Instrumentation: cfg.Instrumentation,
			DB:              cfg.DB,
			Namespace:       "can_cutover",
			Migrations:      []gorp.Migration{legacyMigration(cfg, s.Buses)},
		}); err != nil {
			return nil, err
		}
	}
	if s.Service, err = bus.OpenService(
		ctx,
		busConfig(cfg, s.Buses),
	); !ok(
		err,
		s.Service,
	) {
		return nil, err
	}
	if s.Scan, err = config.OpenService(
		ctx, config.ServiceConfig[ScanConfig, *ScanConfig]{
			DB:              cfg.DB,
			Instrumentation: cfg.Instrumentation,
			Type:            ScanTaskType,
			Ladder:          versions.ScanConfigLadder,
			SetEntryKey:     (*ScanConfig).SetKey,
			PatchEntry:      (*ScanConfig).Patch,
			HashEntry:       (*ScanConfig).HashContent,
		},
	); !ok(err, s.Scan) {
		return nil, err
	}
	return s, nil
}

// busConfig returns the config of the bus service of cfg, whose tasks use buses.
func busConfig(
	cfg ServiceConfig,
	buses *canbus.Service,
) bus.ServiceConfig[ReadConfig, WriteConfig, *ReadConfig, *WriteConfig] {
	c := checker{icds: cfg.ICD, buses: buses}
	return bus.ServiceConfig[ReadConfig, WriteConfig, *ReadConfig, *WriteConfig]{
		DB:              cfg.DB,
		Channels:        icd.ReadChannels(cfg.Channel),
		ICD:             cfg.ICD,
		Make:            deviceMake,
		ReadLadder:      versions.ReadConfigLadder,
		WriteLadder:     versions.WriteConfigLadder,
		ReadReferences:  readConfigReferences(),
		WriteReferences: writeConfigReferences(),
		Entries:         func(c *ReadConfig) []bus.ReadEntry { return c.Entries },
		Targets:         func(c *WriteConfig) []bus.WriteTarget { return c.Targets },
		ReadDevice:      func(c *ReadConfig) *canbus.Key { return c.Device },
		WriteDevice:     func(c *WriteConfig) *canbus.Key { return c.Device },
		DeviceID:        canbus.ResourceID,
		DeviceName: func(
			ctx context.Context,
			snap gorp.Snapshot,
			key canbus.Key,
		) (string, error) {
			var d canbus.Bus
			err := buses.NewRetrieve().
				Where(canbus.MatchKeys(key)).
				Entry(&d).
				Exec(ctx, snap)
			return d.Name, err
		},
		HashDevice:      buses.Hash,
		DeviceTables:    canbus.HashedTables(),
		CheckRead:       c.read,
		CheckWrite:      c.write,
		CheckReadStart:  c.readStart,
		CheckWriteStart: c.writeStart,
		Unframed:        true,
		Instrumentation: cfg.Instrumentation,
	}
}

// Stores returns the config stores the service owns, for registry assembly.
func (s *Service) Stores() []config.Store {
	return append(s.Service.Stores(), s.Scan)
}

// Close closes the service and releases the resources it holds. Close is not safe
// to call concurrently with any other service methods.
func (s *Service) Close() error { return s.closer.Close() }
