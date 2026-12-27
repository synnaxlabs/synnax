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

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/common/wiring"
	"github.com/synnaxlabs/synnax/pkg/service/logix/controller"
	"github.com/synnaxlabs/synnax/pkg/service/logix/versions"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	xconfig "github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/content"
	xio "github.com/synnaxlabs/x/io"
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
type ServiceConfig = controller.ServiceConfig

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
	if s.Controllers, err = controller.OpenService(ctx, cfg); !ok(err, s.Controllers) {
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
		DB:              cfg.DB,
		References:      readConfigReferences(),
		Points:          readPoints,
		Wiring:          wiring.Of(readSlots, places(s.Controllers)),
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
			return s.Controllers.Hash(ctx, snap, h, c.Device)
		},
		HashedTables:  controller.HashedTables(),
		ValidateEntry: validateReadConfig,
	})
}

func (s *Service) openWrite(
	ctx context.Context,
	cfg ServiceConfig,
) (*config.Service[WriteConfig, *WriteConfig], error) {
	return config.OpenService(ctx, config.ServiceConfig[WriteConfig, *WriteConfig]{
		DB:              cfg.DB,
		References:      writeConfigReferences(),
		Points:          writePoints,
		Wiring:          wiring.Of(writeSlots, places(s.Controllers)),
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

func readRates(c *ReadConfig) []*telem.Rate {
	return []*telem.Rate{&c.SampleRate, &c.StreamRate}
}

func scanRates(c *ScanConfig) []*telem.Rate {
	return []*telem.Rate{&c.Rate}
}
