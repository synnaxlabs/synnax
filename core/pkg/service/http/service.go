// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package http stores HTTP servers and the configs of HTTP read, write, and scan tasks.
// It also migrates stored configs and moves their inline fields into ICDs.
package http

import (
	"context"
	"slices"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/http/versions"
	"github.com/synnaxlabs/synnax/pkg/service/http/versions/legacy"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	"github.com/synnaxlabs/synnax/pkg/service/icd/write"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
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

// ServiceConfig is the configuration for opening the HTTP service.
type ServiceConfig struct {
	// DB is the database config records and servers are stored in.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Channel holds the channels that config fields read from and write to.
	//
	// [REQUIRED]
	Channel *channel.Service
	// ICD holds the ICDs whose messages read and write configs use.
	//
	// [REQUIRED]
	ICD *icd.Service
	// Enumeration holds the enumerations that a config from before ICDs gets for its
	// enum values.
	//
	// [REQUIRED]
	Enumeration *enumeration.Service
	// Status stores the status of each server.
	//
	// [REQUIRED]
	Status *status.Service
	// Secret holds the credentials of each server.
	//
	// [REQUIRED]
	Secret *secret.Service
	// Certificate holds the TLS certificates of each server.
	//
	// [REQUIRED]
	Certificate *certificate.Service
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
	c.Enumeration = override.Nil(c.Enumeration, other.Enumeration)
	c.Status = override.Nil(c.Status, other.Status)
	c.Secret = override.Nil(c.Secret, other.Secret)
	c.Certificate = override.Nil(c.Certificate, other.Certificate)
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
	v.NotNil("enumeration", c.Enumeration)
	v.NotNil("status", c.Status)
	v.NotNil("secret", c.Secret)
	v.NotNil("certificate", c.Certificate)
	return v.Error()
}

// Service owns the HTTP servers and the stored configuration records of the HTTP task
// types.
type Service struct {
	// Servers stores HTTP servers.
	Servers *server.Service
	// Read stores http_read task configuration records.
	Read *config.Service[ReadConfig, *ReadConfig]
	// Write stores http_write task configuration records.
	Write *config.Service[WriteConfig, *WriteConfig]
	// Scan stores http_scan task configuration records.
	Scan     *config.Service[ScanConfig, *ScanConfig]
	resolver readResolver
	writes   writeResolver
	closer   xio.MultiCloser
	cfg      ServiceConfig
}

// ScanTaskType is the type of the task that tests, samples, and watches HTTP servers.
const ScanTaskType = "http_scan"

// OpenService opens the HTTP service with the provided configuration. If error is nil,
// the service is ready for use and must be closed by calling Close to prevent resource
// leaks.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (s *Service, err error) {
	cfg, err := xconfig.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	s = &Service{cfg: cfg}
	cleanup, ok := service.NewOpener(ctx, &s.closer)
	defer func() { err = cleanup(err) }()
	if s.Servers, err = server.OpenService(ctx, server.ServiceConfig{
		DB:              cfg.DB,
		Status:          cfg.Status,
		Secret:          cfg.Secret,
		Certificate:     cfg.Certificate,
		Signals:         cfg.Signals,
		Instrumentation: cfg.Instrumentation,
	}); !ok(err, s.Servers) {
		return nil, err
	}
	channels := icd.ReadChannels(cfg.Channel)
	writes := write.NewResolver(cfg.ICD, channels)
	s.resolver = readResolver{
		icds:         cfg.ICD,
		enumerations: cfg.Enumeration,
		channels:     channels,
		imported:     icd.ImportChannels(cfg.Channel),
		servers:      s.Servers,
		reads:        read.NewResolver(cfg.ICD, channels),
		statuses:     cfg.Status,
		writes:       writes,
		ins:          cfg.Instrumentation,
	}
	s.writes = writeResolver{
		icds:         cfg.ICD,
		enumerations: cfg.Enumeration,
		channels:     channels,
		servers:      s.Servers,
		writes:       writes,
		ins:          cfg.Instrumentation,
	}
	if s.Read, err = config.OpenService(
		ctx, readServiceConfig(cfg, s.resolver),
	); !ok(err, s.Read) {
		return nil, err
	}
	if s.Write, err = config.OpenService(
		ctx, writeServiceConfig(cfg, s.writes),
	); !ok(err, s.Write) {
		return nil, err
	}
	if s.Scan, err = config.OpenService(
		ctx, scanServiceConfig(cfg),
	); !ok(err, s.Scan) {
		return nil, err
	}
	return s, nil
}

// scanServiceConfig returns the config of the store of scan tasks.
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

// readServiceConfig returns the config of the store of read tasks, whose references
// reads resolves.
func readServiceConfig(
	cfg ServiceConfig,
	reads readResolver,
) config.ServiceConfig[ReadConfig, *ReadConfig] {
	return config.ServiceConfig[ReadConfig, *ReadConfig]{
		DB:               cfg.DB,
		References:       readConfigReferences(),
		Points:           readPoints,
		Instrumentation:  cfg.Instrumentation,
		Type:             "http_read",
		Migrations:       versions.ReadMigrations,
		LegacyVersion:    legacy.LastVersion,
		Ladder:           versions.ReadConfigLadder,
		Legacy:           &legacy.Read,
		SetEntryKey:      (*ReadConfig).SetKey,
		PatchEntry:       (*ReadConfig).Patch,
		HashEntry:        (*ReadConfig).HashContent,
		HashReferences:   reads.hash,
		CheckReferences:  reads.checkReferences,
		CheckUnits:       reads.checkUnits,
		DetachReferences: reads.detachReferences,
		HashedTables:     hashedTables(),
		Slots:            reads.slots,
		ResolveEntry:     reads.resolve,
		ImportEntry:      reads.importInline,
		ValidateEntry:    (*ReadConfig).Validate,
		ReconcileEntry:   reconcileRead,
	}
}

// writeServiceConfig returns the config of the store of write tasks, whose references
// writes resolves.
func writeServiceConfig(
	cfg ServiceConfig,
	writes writeResolver,
) config.ServiceConfig[WriteConfig, *WriteConfig] {
	return config.ServiceConfig[WriteConfig, *WriteConfig]{
		DB:               cfg.DB,
		References:       writeConfigReferences(),
		Points:           writePoints,
		Instrumentation:  cfg.Instrumentation,
		Type:             "http_write",
		Migrations:       versions.WriteMigrations,
		LegacyVersion:    legacy.LastVersion,
		Ladder:           versions.WriteConfigLadder,
		Legacy:           &legacy.Write,
		SetEntryKey:      (*WriteConfig).SetKey,
		PatchEntry:       (*WriteConfig).Patch,
		HashEntry:        (*WriteConfig).HashContent,
		HashReferences:   writes.hash,
		CheckReferences:  writes.checkReferences,
		DetachReferences: writes.detachReferences,
		HashedTables:     hashedTables(),
		Slots:            writes.slots,
		ResolveEntry:     writes.resolve,
		ReconcileEntry:   reconcileWrite,
		InlineReads:      inlineReads,
		ValidateEntry:    (*WriteConfig).Validate,
	}
}

// hashedTables returns the tables whose records the hash of a config covers.
func hashedTables() []string {
	return slices.Concat(icd.HashedTables(), server.HashedTables())
}

// Close closes the service and releases the resources it holds. Close is not safe
// to call concurrently with any other service methods.
func (s *Service) Close() error { return s.closer.Close() }

// Stores returns the config stores the service owns, for registry assembly.
func (s *Service) Stores() []config.Store {
	return []config.Store{s.Read, s.Write, s.Scan}
}

// inlineReads returns the fields of c that hold a channel to send, in a config from
// before ICDs.
func inlineReads(c *WriteConfig) []*channel.Key {
	if c.Inline == nil {
		return nil
	}
	keys := make([]*channel.Key, len(c.Inline.Endpoints))
	for i := range c.Inline.Endpoints {
		keys[i] = &c.Inline.Endpoints[i].Channel.Channel
	}
	return keys
}

func scanRates(c *ScanConfig) []*telem.Rate {
	return []*telem.Rate{&c.Rate}
}
