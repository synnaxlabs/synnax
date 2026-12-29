// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package backup

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
)

// FactoryConfig is the configuration for the factory of link backup tasks.
type FactoryConfig struct {
	// DB opens the transactions that status writes run in.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Status writes the statuses of the tasks.
	//
	// [REQUIRED]
	Status *status.Service
	// Channel names the channels in the errors that the statuses of the task show.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Link opens the sessions that download the backups.
	//
	// [REQUIRED]
	Link *link.Service
	// Backup keeps the backups.
	//
	// [REQUIRED]
	Backup *Service
	// Clock gives the times of the backups and the waits between them.
	//
	// [OPTIONAL] - Defaults to xtime.Real.
	Clock xtime.Clock
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL]
	alamos.Instrumentation
}

var _ config.Config[FactoryConfig] = FactoryConfig{}

// Override implements config.Config.
func (c FactoryConfig) Override(other FactoryConfig) FactoryConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Status = override.Nil(c.Status, other.Status)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Link = override.Nil(c.Link, other.Link)
	c.Backup = override.Nil(c.Backup, other.Backup)
	c.Clock = override.Nil(c.Clock, other.Clock)
	return c
}

// Validate implements config.Config.
func (c FactoryConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("status", c.Status)
	v.NotNil("channel", c.Channel)
	v.NotNil("link", c.Link)
	v.NotNil("backup", c.Backup)
	v.NotNil("clock", c.Clock)
	return v.Error()
}

type factory struct {
	cfg      FactoryConfig
	reporter driver.ConfigReporter
}

var _ driver.Factory = (*factory)(nil)

// NewFactory returns the factory of link backup tasks.
func NewFactory(cfgs ...FactoryConfig) (driver.Factory, error) {
	cfg, err := config.New(FactoryConfig{Clock: xtime.Real}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &factory{
		cfg: cfg,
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
	if t.Type != taskType {
		return nil, driver.ErrTaskNotHandled
	}
	var cfg TaskConfig
	if err := t.Config.Unmarshal(&cfg); err != nil {
		f.reporter.Report(ctx, t, cmdKey, err)
		return nil, err
	}
	bt, err := newBackupTask(f.cfg, t, cfg)
	if err != nil {
		return nil, err
	}
	// A successful configure writes no status: the start that follows it answers the
	// command, and a "configured" status would answer it first with running false.
	if cfg.AutoStart && cmdKey == driver.NoCommand {
		if err := bt.Start(ctx, cmdKey); err != nil {
			return nil, err
		}
	}
	return bt, nil
}

func (*factory) InitialTasks() []task.Task { return nil }

func (*factory) Name() string { return string(rack.IntegrationLink) }
