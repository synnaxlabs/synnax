// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package pagerduty stores the configs of PagerDuty alert tasks and runs those tasks in
// the Core. An alert task sends a PagerDuty event when a status it watches changes.
package pagerduty

import (
	"context"
	"slices"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/pagerduty/versions"
	"github.com/synnaxlabs/synnax/pkg/service/pagerduty/versions/legacy"
	v1 "github.com/synnaxlabs/synnax/pkg/service/pagerduty/versions/v1"
	v2 "github.com/synnaxlabs/synnax/pkg/service/pagerduty/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	xconfig "github.com/synnaxlabs/x/config"
	xio "github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/service"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for opening the PagerDuty task config service.
type ServiceConfig struct {
	// DB is the database config records are stored in.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Secret stores the routing key of each alert task.
	//
	// [REQUIRED]
	Secret *secret.Service
	// Rack is the Core's rack, which runs every alert task.
	//
	// [REQUIRED]
	Rack rack.Key
	alamos.Instrumentation
}

var _ xconfig.Config[ServiceConfig] = ServiceConfig{}

// Override implements xconfig.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.DB = override.Nil(c.DB, other.DB)
	c.Secret = override.Nil(c.Secret, other.Secret)
	c.Rack = override.Numeric(c.Rack, other.Rack)
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	return c
}

// Validate implements xconfig.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("secret", c.Secret)
	v.NonZero("rack", c.Rack)
	return v.Error()
}

// Service owns the stored configuration records of the PagerDuty alert task type.
type Service struct {
	// Alert stores pagerduty_alert task configuration records.
	Alert  *config.Service[TaskConfig, *TaskConfig]
	create v2.CreateSecret
	closer xio.MultiCloser
}

// OpenService opens the PagerDuty task config service with the provided configuration.
// If error is nil, the service is ready for use and must be closed by calling Close to
// prevent resource leaks.
func OpenService(ctx context.Context, cfgs ...ServiceConfig) (s *Service, err error) {
	cfg, err := xconfig.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	create := createSecret(cfg.Secret)
	ladder := versions.TaskConfigLadder
	ladder.Links = append(slices.Clip(ladder.Links), routingKeyLink)
	s = &Service{create: create}
	cleanup, ok := service.NewOpener(ctx, &s.closer)
	defer func() { err = cleanup(err) }()
	if s.Alert, err = config.OpenService(
		ctx, config.ServiceConfig[TaskConfig, *TaskConfig]{
			DB: cfg.DB,
			References: append(
				taskConfigReferences(),
				routingKeyReference(cfg.Secret, cfg.Rack),
			),
			Instrumentation: cfg.Instrumentation,
			Type:            AlertTaskType,
			LegacyVersion:   legacy.LastVersion,
			Ladder:          ladder,
			Legacy:          &legacy.Alert,
			Migrations: []gorp.Migration{
				v1.StatusKeysMigration,
				v2.Migration,
			},
			SetEntryKey: (*TaskConfig).SetKey,
			PatchEntry:  (*TaskConfig).Patch,
			HashEntry:   (*TaskConfig).HashContent,
			ResolveEntry: func(
				_ context.Context,
				_ gorp.Snapshot,
				name string,
				_, c *TaskConfig,
			) (func(context.Context, gorp.Tx) error, error) {
				return v2.ResolveTaskConfig(create, name, c), nil
			},
		},
	); !ok(err, s.Alert) {
		return nil, err
	}
	return s, nil
}

// Close closes the service and releases the resources it holds. Close is not safe to
// call concurrently with any other service methods.
func (s *Service) Close() error { return s.closer.Close() }

// Stores returns the config stores the service owns, for registry assembly.
func (s *Service) Stores() []config.Store {
	return []config.Store{s.Alert}
}

// routingKeyLink is the link of an exported alert config that routingKeyReference
// keeps.
var routingKeyLink = imex.Link{Path: "routing_key", Type: resource.TypeSecret}

// routingKeyReference returns the reference from each alert config to the secret that
// holds its routing key, which the Core reads on coreRack.
func routingKeyReference(
	secrets *secret.Service,
	coreRack rack.Key,
) gorp.Reference[uuid.UUID, *TaskConfig] {
	return secret.NewReference(secrets, secret.ReferenceConfig[uuid.UUID, *TaskConfig]{
		Name: "routing_key",
		Targets: func(c *TaskConfig) []secret.Key {
			if c.RoutingKey == nil {
				return nil
			}
			return []secret.Key{*c.RoutingKey}
		},
		Rack: func(*TaskConfig) rack.Key { return coreRack },
		Detach: func(c *TaskConfig, key secret.Key) {
			if c.RoutingKey != nil && *c.RoutingKey == key {
				c.RoutingKey = nil
			}
		},
	})
}

func createSecret(svc *secret.Service) v2.CreateSecret {
	return func(
		ctx context.Context,
		tx gorp.Tx,
		key secret.Key,
		name string,
		value []byte,
	) error {
		s := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Key: key, Name: name},
		}}
		// Two tasks can have one name, in two projects or from an older release.
		return svc.NewWriter(tx).WithRenameIfTaken(true).Create(ctx, &s, value)
	}
}
