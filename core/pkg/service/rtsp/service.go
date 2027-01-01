// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package rtsp stores RTSP cameras and the configs of RTSP tasks. It also runs those
// tasks in the Core, which read the video of the cameras into channels.
package rtsp

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp/camera"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp/versions"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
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
	// readTaskType is the type of a task that reads one stream of a camera.
	readTaskType = "rtsp_read"
	// ScanTaskType is the type of the internal task that checks cameras.
	ScanTaskType = "rtsp_scan"
)

// ServiceConfig is the configuration for opening a Service.
type ServiceConfig struct {
	// DB is the database config records and cameras are stored in.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Channel holds the channels that cameras write.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Status stores the status of each camera.
	//
	// [REQUIRED]
	Status *status.Service
	// Secret holds the password of each camera.
	//
	// [REQUIRED]
	Secret *secret.Service
	// Certificate holds the TLS certificates of each camera.
	//
	// [REQUIRED]
	Certificate *certificate.Service
	// Rack holds the racks that connect to cameras.
	//
	// [REQUIRED]
	Rack *rack.Service
	// Signals publishes camera changes.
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
	c.Status = override.Nil(c.Status, other.Status)
	c.Secret = override.Nil(c.Secret, other.Secret)
	c.Certificate = override.Nil(c.Certificate, other.Certificate)
	c.Rack = override.Nil(c.Rack, other.Rack)
	c.Signals = override.Nil(c.Signals, other.Signals)
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	return c
}

// Validate implements xconfig.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("channel", c.Channel)
	v.NotNil("status", c.Status)
	v.NotNil("secret", c.Secret)
	v.NotNil("certificate", c.Certificate)
	v.NotNil("rack", c.Rack)
	return v.Error()
}

// Service stores RTSP cameras and the configuration records of RTSP tasks.
type Service struct {
	// Cameras stores RTSP cameras.
	Cameras *camera.Service
	// Scan stores rtsp_scan task configuration records.
	Scan *config.Service[ScanConfig, *ScanConfig]
	// Read stores rtsp_read task configuration records.
	Read     *config.Service[ReadConfig, *ReadConfig]
	channels *channel.Service
	closer   xio.MultiCloser
}

// OpenService opens a Service. The caller must close it.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (s *Service, err error) {
	cfg, err := xconfig.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	s = &Service{channels: cfg.Channel}
	cleanup, ok := service.NewOpener(ctx, &s.closer)
	defer func() { err = cleanup(err) }()
	if s.Cameras, err = camera.OpenService(ctx, camera.ServiceConfig{
		DB:              cfg.DB,
		Status:          cfg.Status,
		Secret:          cfg.Secret,
		Certificate:     cfg.Certificate,
		Rack:            cfg.Rack,
		Signals:         cfg.Signals,
		Instrumentation: cfg.Instrumentation,
	}); !ok(err, s.Cameras) {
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
	if s.Read, err = config.OpenService(
		ctx, config.ServiceConfig[ReadConfig, *ReadConfig]{
			DB:              cfg.DB,
			Instrumentation: cfg.Instrumentation,
			Type:            readTaskType,
			Ladder:          versions.ReadConfigLadder,
			References:      readConfigReferences(),
			SetEntryKey:     (*ReadConfig).SetKey,
			PatchEntry:      (*ReadConfig).Patch,
			HashEntry:       (*ReadConfig).HashContent,
			HashReferences: func(
				ctx context.Context,
				snap gorp.Snapshot,
				c *ReadConfig,
				h *content.Hash,
			) error {
				return s.Cameras.Hash(ctx, snap, h, c.Device)
			},
			CheckReferences: s.checkReferences,
			Slots:           s.readSlots,
			Points:          readPoints,
			HashedTables:    append(camera.HashedTables(), "channel"),
		},
	); !ok(err, s.Read) {
		return nil, err
	}
	return s, nil
}

// Close closes the service and releases the resources it holds. Close is not safe to
// call concurrently with any other service methods.
func (s *Service) Close() error { return s.closer.Close() }

// Stores returns the config stores the service owns, for registry assembly.
func (s *Service) Stores() []config.Store { return []config.Store{s.Scan, s.Read} }

func scanRates(c *ScanConfig) []*telem.Rate {
	return []*telem.Rate{&c.Rate}
}
