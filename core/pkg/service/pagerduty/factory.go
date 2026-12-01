// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package pagerduty

import (
	"context"

	"github.com/PagerDuty/go-pagerduty"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// DefaultEventsEndpoint is the base URL of the public PagerDuty Events API v2.
const DefaultEventsEndpoint = "https://events.pagerduty.com"

// FactoryConfig is the configuration for the PagerDuty factory.
type FactoryConfig struct {
	// DB opens the transactions that status writes run in.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Status is the status service for observing status changes.
	//
	// [REQUIRED]
	Status *status.Service
	// Secret resolves the routing key of a task when the task starts.
	//
	// [REQUIRED]
	Secret *secret.Service
	// EventsEndpoint is the base URL of the PagerDuty Events API v2.
	//
	// [OPTIONAL] - Defaults to DefaultEventsEndpoint.
	EventsEndpoint string
	alamos.Instrumentation
}

var _ config.Config[FactoryConfig] = FactoryConfig{}

// Override overrides the factory configuration with the given other configuration.
func (c FactoryConfig) Override(other FactoryConfig) FactoryConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Status = override.Nil(c.Status, other.Status)
	c.Secret = override.Nil(c.Secret, other.Secret)
	c.EventsEndpoint = override.String(c.EventsEndpoint, other.EventsEndpoint)
	return c
}

// Validate validates the factory configuration.
func (c FactoryConfig) Validate() error {
	v := validate.New("pagerduty.factory")
	v.NotNil("db", c.DB)
	v.NotNil("status", c.Status)
	v.NotNil("secret", c.Secret)
	v.NotEmptyString("events_endpoint", c.EventsEndpoint)
	return v.Error()
}

type factory struct {
	cfg      FactoryConfig
	client   *pagerduty.Client
	reporter driver.ConfigReporter
}

var _ driver.Factory = (*factory)(nil)

// NewFactory creates a new PagerDuty factory.
func NewFactory(cfgs ...FactoryConfig) (driver.Factory, error) {
	cfg, err := config.New(
		FactoryConfig{EventsEndpoint: DefaultEventsEndpoint},
		cfgs...,
	)
	if err != nil {
		return nil, err
	}
	return &factory{
		cfg: cfg,
		client: pagerduty.NewClient(
			"",
			pagerduty.WithV2EventsAPIEndpoint(cfg.EventsEndpoint),
		),
		reporter: driver.ConfigReporter{
			DB:              cfg.DB,
			Status:          cfg.Status,
			Instrumentation: cfg.Instrumentation,
		},
	}, nil
}

func (f *factory) ConfigureTask(
	ctx context.Context,
	t task.Task,
	cmdKey string,
) (driver.Task, error) {
	if t.Type != AlertTaskType {
		return nil, driver.ErrTaskNotHandled
	}
	var cfg TaskConfig
	if err := t.Config.Unmarshal(&cfg); err != nil {
		f.reporter.Report(ctx, t, cmdKey, err)
		return nil, err
	}
	if err := validateConfig(cfg); err != nil {
		f.reporter.Report(ctx, t, cmdKey, err)
		return nil, err
	}
	pdTask, err := newAlertTask(f.cfg, f.client, t, cfg)
	if err != nil {
		return nil, err
	}
	// A successful configure writes no status: the start that follows it answers the
	// command, and a "configured" status would answer it first with running false.
	if cfg.AutoStart && cmdKey == driver.NoCommand {
		if err := pdTask.Start(ctx, cmdKey); err != nil {
			return nil, err
		}
	}
	return pdTask, nil
}

func (f *factory) InitialTasks() []task.Task { return nil }

func (f *factory) Name() string { return "pagerduty" }
