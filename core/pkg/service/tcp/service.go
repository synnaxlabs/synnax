// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package tcp stores TCP servers and the configs of the tasks that read and send ICD
// messages on a TCP connection.
package tcp

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/bus"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/synnax/pkg/service/tcp/server"
	"github.com/synnaxlabs/synnax/pkg/service/tcp/versions"
	xconfig "github.com/synnaxlabs/x/config"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/service"
	"github.com/synnaxlabs/x/validate"
)

// ScanTaskType is the type of the task that tests the connection to a TCP server.
const ScanTaskType = "tcp_scan"

// ServiceConfig is the configuration for opening the TCP service.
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
	// Status stores the status of each server.
	//
	// [REQUIRED]
	Status *status.Service
	// Signals publishes server changes.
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

// Service owns the TCP servers and the stored configuration records of the TCP task
// types.
type Service struct {
	// Service stores tcp_read and tcp_write task configuration records.
	*bus.Service[ReadConfig, WriteConfig, *ReadConfig, *WriteConfig]
	// Servers stores TCP servers.
	Servers *server.Service
	// Scan stores tcp_scan task configuration records.
	Scan   *config.Service[ScanConfig, *ScanConfig]
	closer xio.MultiCloser
}

// busConfig returns the config of the stores of read and write tasks, whose devices are
// in servers.
func busConfig(
	cfg ServiceConfig,
	servers *server.Service,
) bus.ServiceConfig[ReadConfig, WriteConfig, *ReadConfig, *WriteConfig] {
	return bus.ServiceConfig[ReadConfig, WriteConfig, *ReadConfig, *WriteConfig]{
		DB:              cfg.DB,
		Channels:        icd.ReadChannels(cfg.Channel),
		ICD:             cfg.ICD,
		Make:            "tcp",
		ReadLadder:      versions.ReadConfigLadder,
		WriteLadder:     versions.WriteConfigLadder,
		ReadReferences:  readConfigReferences(),
		WriteReferences: writeConfigReferences(),
		Entries:         func(c *ReadConfig) []bus.ReadEntry { return c.Entries },
		Targets:         func(c *WriteConfig) []bus.WriteTarget { return c.Targets },
		ReadDevice:      func(c *ReadConfig) *server.Key { return c.Device },
		WriteDevice:     func(c *WriteConfig) *server.Key { return c.Device },
		DeviceID:        server.ResourceID,
		DeviceName: func(
			ctx context.Context,
			snap gorp.Snapshot,
			key server.Key,
		) (string, error) {
			var d server.Server
			err := servers.NewRetrieve().
				Where(server.MatchKeys(key)).
				Entry(&d).
				Exec(ctx, snap)
			return d.Name, err
		},
		HashDevice:      servers.Hash,
		DeviceTables:    server.HashedTables(),
		Instrumentation: cfg.Instrumentation,
	}
}

// OpenService opens the TCP service with the provided configuration. If error is nil,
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
	if s.Servers, err = server.OpenService(ctx, hardware.Config{
		DB:              cfg.DB,
		Status:          cfg.Status,
		Signals:         cfg.Signals,
		Instrumentation: cfg.Instrumentation,
	}); !ok(err, s.Servers) {
		return nil, err
	}
	if s.Service, err = bus.OpenService(
		ctx, busConfig(cfg, s.Servers),
	); !ok(err, s.Service) {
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

// Stores returns the config stores the service owns, for registry assembly.
func (s *Service) Stores() []config.Store {
	return append(s.Service.Stores(), s.Scan)
}

// Close closes the service and releases the resources it holds. Close is not safe
// to call concurrently with any other service methods.
func (s *Service) Close() error { return s.closer.Close() }
