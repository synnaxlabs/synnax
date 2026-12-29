// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package kafka stores Kafka clusters and the configs of Kafka read, write, and scan
// tasks. It also runs those tasks in the Core.
package kafka

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	"github.com/synnaxlabs/synnax/pkg/service/icd/write"
	"github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	"github.com/synnaxlabs/synnax/pkg/service/kafka/versions"
	v1 "github.com/synnaxlabs/synnax/pkg/service/kafka/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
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

const (
	// ScanTaskType is the type of the internal task that tests and watches cluster
	// connections.
	ScanTaskType = "kafka_scan"
	// ReadTaskType is the type of the task that consumes a topic into channels.
	ReadTaskType = "kafka_read"
	// WriteTaskType is the type of the task that produces channel samples to a topic.
	WriteTaskType = "kafka_write"
)

// ServiceConfig is the configuration for opening the Kafka service.
type ServiceConfig struct {
	// DB is the database config records and clusters are stored in.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Channel holds the channels that config fields read from and write to.
	//
	// [REQUIRED]
	Channel *channel.Service
	// ICD holds the ICDs whose messages read records decode and write targets send,
	// and creates the ICD of a read config from before ICDs.
	//
	// [REQUIRED]
	ICD *icd.Service
	// Enumeration holds the enumerations that a config from before ICDs gets for its
	// enum values.
	//
	// [REQUIRED]
	Enumeration *enumeration.Service
	// Status stores the status of each cluster.
	//
	// [REQUIRED]
	Status *status.Service
	// Secret holds the password of each cluster.
	//
	// [REQUIRED]
	Secret *secret.Service
	// Certificate holds the TLS certificates of each cluster.
	//
	// [REQUIRED]
	Certificate *certificate.Service
	// Rack holds the racks that connect to clusters.
	//
	// [REQUIRED]
	Rack *rack.Service
	// Signals publishes cluster changes.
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
	v.NotNil("icd", c.ICD)
	v.NotNil("enumeration", c.Enumeration)
	v.NotNil("status", c.Status)
	v.NotNil("secret", c.Secret)
	v.NotNil("certificate", c.Certificate)
	v.NotNil("rack", c.Rack)
	return v.Error()
}

// Service owns the Kafka clusters and the stored configuration records of the Kafka
// task types.
type Service struct {
	// Clusters stores Kafka clusters.
	Clusters *cluster.Service
	// Read stores kafka_read task configuration records.
	Read *config.Service[ReadConfig, *ReadConfig]
	// Write stores kafka_write task configuration records.
	Write *config.Service[WriteConfig, *WriteConfig]
	// Scan stores kafka_scan task configuration records.
	Scan     *config.Service[ScanConfig, *ScanConfig]
	resolver readResolver
	writes   writeResolver
	closer   xio.MultiCloser
	cfg      ServiceConfig
}

// OpenService opens the Kafka service with the provided configuration. If error is nil,
// the service is ready for use and must be closed by calling Close to prevent resource
// leaks.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (s *Service, err error) {
	cfg, err := xconfig.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	channels := icd.ReadChannels(cfg.Channel)
	s = &Service{cfg: cfg, resolver: readResolver{
		icds:         cfg.ICD,
		enumerations: cfg.Enumeration,
		channels:     channels,
		imported:     icd.ImportChannels(cfg.Channel),
		reads:        read.NewResolver(cfg.ICD, channels),
		ins:          cfg.Instrumentation,
	}}
	cleanup, ok := service.NewOpener(ctx, &s.closer)
	defer func() { err = cleanup(err) }()
	if s.Clusters, err = cluster.OpenService(ctx, cluster.ServiceConfig{
		DB:              cfg.DB,
		Status:          cfg.Status,
		Secret:          cfg.Secret,
		Certificate:     cfg.Certificate,
		Rack:            cfg.Rack,
		Signals:         cfg.Signals,
		Instrumentation: cfg.Instrumentation,
	}); !ok(err, s.Clusters) {
		return nil, err
	}
	if s.Read, err = config.OpenService(
		ctx, s.readServiceConfig(cfg),
	); !ok(err, s.Read) {
		return nil, err
	}
	s.writes = writeResolver{
		icds:         cfg.ICD,
		enumerations: cfg.Enumeration,
		channels:     channels,
		writes:       write.NewResolver(cfg.ICD, channels),
		ins:          cfg.Instrumentation,
	}
	if s.Write, err = config.OpenService(
		ctx, s.writeServiceConfig(cfg),
	); !ok(err, s.Write) {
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

// writeServiceConfig returns the config of the store of write tasks, whose references
// the resolver of s resolves.
func (s *Service) writeServiceConfig(
	cfg ServiceConfig,
) config.ServiceConfig[WriteConfig, *WriteConfig] {
	return config.ServiceConfig[WriteConfig, *WriteConfig]{
		DB:               cfg.DB,
		References:       writeConfigReferences(),
		Points:           writePoints,
		Slots:            s.writeSlots,
		Instrumentation:  cfg.Instrumentation,
		Type:             WriteTaskType,
		Ladder:           versions.WriteConfigLadder,
		Migrations:       []gorp.Migration{v1.WriteMigration},
		SetEntryKey:      (*WriteConfig).SetKey,
		PatchEntry:       (*WriteConfig).Patch,
		HashEntry:        (*WriteConfig).HashContent,
		HashReferences:   s.writes.hash,
		CheckReferences:  s.writes.checkReferences,
		DetachReferences: s.writes.detachReferences,
		HashedTables:     hashedTables(),
		ResolveEntry:     s.writes.resolve,
		InlineReads:      inlineReads,
		ValidateEntry:    (*WriteConfig).Validate,
	}
}

// readServiceConfig returns the config of the read task config service, which resolves
// records with the resolver of s.
func (s *Service) readServiceConfig(
	cfg ServiceConfig,
) config.ServiceConfig[ReadConfig, *ReadConfig] {
	return config.ServiceConfig[ReadConfig, *ReadConfig]{
		DB:               cfg.DB,
		References:       readConfigReferences(),
		Points:           readPoints,
		Slots:            s.readSlots,
		Instrumentation:  cfg.Instrumentation,
		Type:             ReadTaskType,
		Ladder:           versions.ReadConfigLadder,
		Migrations:       []gorp.Migration{v1.ReadMigration},
		SetEntryKey:      (*ReadConfig).SetKey,
		PatchEntry:       (*ReadConfig).Patch,
		HashEntry:        (*ReadConfig).HashContent,
		HashReferences:   s.resolver.hash,
		CheckReferences:  s.resolver.checkReferences,
		CheckUnits:       s.resolver.checkUnits,
		DetachReferences: s.resolver.detachReferences,
		HashedTables:     hashedTables(),
		ResolveEntry:     s.resolver.resolve,
		ValidateEntry:    (*ReadConfig).Validate,
	}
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
	keys := make([]*channel.Key, len(c.Inline.Channels))
	for i := range c.Inline.Channels {
		keys[i] = &c.Inline.Channels[i].Channel
	}
	return keys
}

func scanRates(c *ScanConfig) []*telem.Rate {
	return []*telem.Rate{&c.Rate}
}

// hashedTables returns the tables of the records that the hash of a config depends on:
// those of its ICD messages, and the channels whose data types it binds.
func hashedTables() []string { return append(icd.HashedTables(), "channel") }
