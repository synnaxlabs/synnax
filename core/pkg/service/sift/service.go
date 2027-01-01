// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package sift

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	"github.com/synnaxlabs/synnax/pkg/service/sift/versions"
	v1 "github.com/synnaxlabs/synnax/pkg/service/sift/versions/v1"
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

// ServiceConfig is the configuration for opening a Service.
type ServiceConfig struct {
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL]
	alamos.Instrumentation
	// DB is the database config records and environments are stored in.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Status stores the status of each environment.
	//
	// [REQUIRED]
	Status *status.Service
	// Secret holds the API key of each environment.
	//
	// [REQUIRED]
	Secret *secret.Service
	// Certificate holds the TLS certificates of each environment.
	//
	// [REQUIRED]
	Certificate *certificate.Service
	// Rack holds the racks that connect to environments.
	//
	// [REQUIRED]
	Rack *rack.Service
	// Signals publishes environment changes.
	//
	// [OPTIONAL]
	Signals *signals.Provider
}

var _ xconfig.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Status = override.Nil(c.Status, other.Status)
	c.Secret = override.Nil(c.Secret, other.Secret)
	c.Certificate = override.Nil(c.Certificate, other.Certificate)
	c.Rack = override.Nil(c.Rack, other.Rack)
	c.Signals = override.Nil(c.Signals, other.Signals)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("status", c.Status)
	v.NotNil("secret", c.Secret)
	v.NotNil("certificate", c.Certificate)
	v.NotNil("rack", c.Rack)
	return v.Error()
}

// Service stores Sift environments and the configuration records of Sift tasks.
type Service struct {
	// Environments stores Sift environments.
	Environments *environment.Service
	// Scan stores sift_scan task configuration records.
	Scan *config.Service[ScanConfig, *ScanConfig]
	// Stream stores sift_stream task configuration records.
	Stream *config.Service[StreamConfig, *StreamConfig]
	closer xio.MultiCloser
	cfg    ServiceConfig
}

// OpenService opens a Service. The caller must close it.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (s *Service, err error) {
	cfg, err := xconfig.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	s = &Service{cfg: cfg}
	cleanup, ok := service.NewOpener(ctx, &s.closer)
	defer func() { err = cleanup(err) }()
	if s.Environments, err = environment.OpenService(ctx, environment.ServiceConfig{
		DB:              cfg.DB,
		Status:          cfg.Status,
		Secret:          cfg.Secret,
		Certificate:     cfg.Certificate,
		Rack:            cfg.Rack,
		Signals:         cfg.Signals,
		Instrumentation: cfg.Instrumentation,
	}); !ok(err, s.Environments) {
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
	if s.Stream, err = config.OpenService(
		ctx, config.ServiceConfig[StreamConfig, *StreamConfig]{
			DB:              cfg.DB,
			Instrumentation: cfg.Instrumentation,
			Type:            StreamTaskType,
			Ladder:          versions.StreamConfigLadder,
			Migrations:      []gorp.Migration{v1.StreamMigration},
			References:      streamConfigReferences(),
			SetEntryKey:     (*StreamConfig).SetKey,
			PatchEntry:      (*StreamConfig).Patch,
			HashEntry:       (*StreamConfig).HashContent,
		},
	); !ok(err, s.Stream) {
		return nil, err
	}
	return s, nil
}

// Close closes the service and releases the resources it holds. Close is not safe to
// call concurrently with any other service methods.
func (s *Service) Close() error { return s.closer.Close() }

// Stores returns the config stores the service owns, for registry assembly.
func (s *Service) Stores() []config.Store { return []config.Store{s.Scan, s.Stream} }

func scanRates(c *ScanConfig) []*telem.Rate {
	return []*telem.Rate{&c.Rate}
}
