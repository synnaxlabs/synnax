// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package logix stores the Allen-Bradley Logix controllers and the task configs that
// the Driver uses to run Logix tasks.
package logix

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/logix/controller"
	"github.com/synnaxlabs/synnax/pkg/service/logix/versions"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	xconfig "github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/content"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/service"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

const (
	// ReadTaskType is the type of the task that reads the tags of a controller.
	ReadTaskType = "logix_read"
	// WriteTaskType is the type of the task that writes the tags of a controller.
	WriteTaskType = "logix_write"
	// ScanTaskType is the type of the task that tests and watches Logix controllers.
	ScanTaskType = "logix_scan"
)

// ServiceConfig is the configuration for opening a Service.
type ServiceConfig struct {
	// DB is the database config records and controllers are stored in.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Status stores the status of each controller.
	//
	// [REQUIRED]
	Status *status.Service
	// Rack holds the racks that connect to the controllers.
	//
	// [REQUIRED]
	Rack *rack.Service
	// Scale stores the scales that read channels use.
	//
	// [REQUIRED]
	Scale *scale.Service
	// Channel returns the data types of the channels that the entries of a task hold.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Signals publishes controller changes.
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
	c.Status = override.Nil(c.Status, other.Status)
	c.Rack = override.Nil(c.Rack, other.Rack)
	c.Scale = override.Nil(c.Scale, other.Scale)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Signals = override.Nil(c.Signals, other.Signals)
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	return c
}

// Validate implements xconfig.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("status", c.Status)
	v.NotNil("rack", c.Rack)
	v.NotNil("scale", c.Scale)
	v.NotNil("channel", c.Channel)
	return v.Error()
}

// Service owns the Logix controllers and the stored configuration records of the Logix
// task types.
type Service struct {
	// Controllers stores Logix controllers.
	Controllers *controller.Service
	// Read stores logix_read task configuration records.
	Read *config.Service[ReadConfig, *ReadConfig]
	// Write stores logix_write task configuration records.
	Write *config.Service[WriteConfig, *WriteConfig]
	// Scan stores logix_scan task configuration records.
	Scan   *config.Service[ScanConfig, *ScanConfig]
	closer xio.MultiCloser
}

// OpenService opens the Logix service with the provided configuration. If error is nil,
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
	if s.Controllers, err = controller.OpenService(ctx, controller.ServiceConfig{
		DB:              cfg.DB,
		Status:          cfg.Status,
		Rack:            cfg.Rack,
		Signals:         cfg.Signals,
		Instrumentation: cfg.Instrumentation,
	}); !ok(err, s.Controllers) {
		return nil, err
	}
	if s.Read, err = s.openRead(ctx, cfg); !ok(err, s.Read) {
		return nil, err
	}
	if s.Write, err = s.openWrite(ctx, cfg); !ok(err, s.Write) {
		return nil, err
	}
	if s.Scan, err = config.OpenService(
		ctx, config.ServiceConfig[ScanConfig, *ScanConfig]{
			DB:              cfg.DB,
			Instrumentation: cfg.Instrumentation,
			Type:            ScanTaskType,
			Rates:           scanRates,
			Ladder:          versions.ScanConfigLadder,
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

func (s *Service) openRead(
	ctx context.Context,
	cfg ServiceConfig,
) (*config.Service[ReadConfig, *ReadConfig], error) {
	return config.OpenService(ctx, config.ServiceConfig[ReadConfig, *ReadConfig]{
		DB:         cfg.DB,
		References: readConfigReferences(),
		Points:     readPoints,
		Placement: config.NewTextPlacement(
			"tag",
			func(c *ReadConfig) []ReadChannel { return c.Channels },
			func(ch ReadChannel) (string, string) { return ch.Key, ch.Tag },
			config.Shared,
		),
		Slots:           readSlots(cfg.Channel),
		Instrumentation: cfg.Instrumentation,
		Type:            ReadTaskType,
		Rates:           readRates,
		Ladder:          versions.ReadConfigLadder,
		SetEntryKey:     (*ReadConfig).SetKey,
		PatchEntry:      (*ReadConfig).Patch,
		HashEntry:       (*ReadConfig).HashContent,
		HashReferences: func(
			ctx context.Context,
			snap gorp.Snapshot,
			c *ReadConfig,
			h *content.Hash,
		) error {
			if err := s.Controllers.Hash(ctx, snap, h, c.Device); err != nil {
				return err
			}
			return cfg.Scale.Hash(ctx, snap, h, scalesOf(c)...)
		},
		HashedTables:  append(controller.HashedTables(), scale.HashedTables()...),
		ValidateEntry: validateReadConfig,
		ValidateSave:  (*ReadConfig).ValidateSave,
	})
}

func (s *Service) openWrite(
	ctx context.Context,
	cfg ServiceConfig,
) (*config.Service[WriteConfig, *WriteConfig], error) {
	return config.OpenService(ctx, config.ServiceConfig[WriteConfig, *WriteConfig]{
		DB:         cfg.DB,
		References: writeConfigReferences(),
		Points:     writePoints,
		Placement: config.NewTextPlacement(
			"tag",
			func(c *WriteConfig) []WriteChannel { return c.Channels },
			func(ch WriteChannel) (string, string) { return ch.Key, ch.Tag },
			config.NotShared,
		),
		Slots:           writeSlots,
		Instrumentation: cfg.Instrumentation,
		Type:            WriteTaskType,
		Ladder:          versions.WriteConfigLadder,
		SetEntryKey:     (*WriteConfig).SetKey,
		PatchEntry:      (*WriteConfig).Patch,
		HashEntry:       (*WriteConfig).HashContent,
		HashReferences: func(
			ctx context.Context,
			snap gorp.Snapshot,
			c *WriteConfig,
			h *content.Hash,
		) error {
			return s.Controllers.Hash(ctx, snap, h, c.Device)
		},
		HashedTables:  controller.HashedTables(),
		ValidateEntry: (*WriteConfig).Validate,
	})
}

// Close closes the service and releases the resources it holds. Close is not safe to
// call concurrently with any other service methods.
func (s *Service) Close() error { return s.closer.Close() }

// Stores returns the config stores the service owns, for registry assembly.
func (s *Service) Stores() []config.Store {
	return []config.Store{s.Read, s.Write, s.Scan}
}

func validateReadConfig(c *ReadConfig) error {
	v := validate.New()
	v.Exec(c.Validate)
	v.Ternary("stream_rate", c.StreamRate == 0, "must be greater than 0")
	return v.Error()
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
