// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package task implements the Driver task and factory infrastructure for executing
// compiled Arc programs. It is split out from arc/runtime so that arc/runtime (the core
// the calculation compiler depends on) does not import the Arc service package, which
// would otherwise form an import cycle once the Arc service depends on the
// action-dispatch stack.
package task

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/arc/stl/wasm"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/control"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/runtime"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// Type is the type identifier for Arc tasks.
const Type = "arc"

// GetProgramFunc retrieves an automation with its compiled Program by key, for the
// Driver of a rack that takes the program to run.
type GetProgramFunc func(context.Context, arc.Key, rack.Key) (arc.AutomationArc, error)

// FactoryConfig is the configuration for creating an Arc factory.
type FactoryConfig struct {
	// DB holds the records that the factory reads, and stores task statuses.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Channel is used for retrieving channel information.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Framer is used for reading/writing telemetry.
	//
	// [REQUIRED]
	Framer *framer.Service
	// Control observes who controls the channels that tasks write.
	//
	// [REQUIRED]
	Control *control.Service
	// Status is used by the Arc status module.
	//
	// [REQUIRED]
	Status *status.Service
	// GetProgram retrieves an automation with its compiled Program by key, for the
	// Driver of the task's rack that takes it to run. It compiles again itself when
	// writes change what it read.
	//
	// [REQUIRED]
	GetProgram GetProgramFunc
	// Ranger is used by the Arc ranges module to create and update ranges.
	//
	// [REQUIRED]
	Ranger *ranger.Service
	// Now returns the wall clock each task's runtime stamps its cycles from.
	//
	// [OPTIONAL] - Defaults to telem.Now.
	Now func() telem.TimeStamp
	// LoopBudget is the loop iterations and function calls that a task's program can
	// run in one cycle. A cycle that runs more stops the task with an error status.
	//
	// [OPTIONAL] - Defaults to runtime.DefaultLoopBudget.
	LoopBudget int64
	// BatchCapacity is the guest memory in bytes that each node of a task's program can
	// take for one call over a series. A longer series runs in slices that fit.
	//
	// [OPTIONAL] - Defaults to wasm.DefaultBatchCapacity.
	BatchCapacity uint32
	// StatusWindow is the least time between two statuses that show the active scopes
	// of a task's program. Changes inside the window merge into the last one.
	//
	// [OPTIONAL] - Defaults to telem.Second.
	StatusWindow telem.TimeSpan
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL]
	alamos.Instrumentation
}

var (
	_                    config.Config[FactoryConfig] = FactoryConfig{}
	DefaultFactoryConfig                              = FactoryConfig{
		Now:           telem.Now,
		LoopBudget:    runtime.DefaultLoopBudget,
		BatchCapacity: wasm.DefaultBatchCapacity,
		StatusWindow:  telem.Second,
	}
)

func (c FactoryConfig) Override(other FactoryConfig) FactoryConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Framer = override.Nil(c.Framer, other.Framer)
	c.Control = override.Nil(c.Control, other.Control)
	c.Status = override.Nil(c.Status, other.Status)
	c.GetProgram = override.Nil(c.GetProgram, other.GetProgram)
	c.Ranger = override.Nil(c.Ranger, other.Ranger)
	c.Now = override.Nil(c.Now, other.Now)
	c.LoopBudget = override.Numeric(c.LoopBudget, other.LoopBudget)
	c.BatchCapacity = override.Numeric(c.BatchCapacity, other.BatchCapacity)
	c.StatusWindow = override.Numeric(c.StatusWindow, other.StatusWindow)
	return c
}

func (c FactoryConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("channel", c.Channel)
	v.NotNil("framer", c.Framer)
	v.NotNil("control", c.Control)
	v.NotNil("status", c.Status)
	v.NotNil("get_program", c.GetProgram)
	v.NotNil("ranger", c.Ranger)
	v.Positive("loop_budget", c.LoopBudget)
	v.Positive("status_window", c.StatusWindow)
	return v.Error()
}

type factory struct {
	cfg      FactoryConfig
	reporter driver.ConfigReporter
}

var _ driver.Factory = (*factory)(nil)

// NewFactory creates a new Arc factory.
func NewFactory(cfgs ...FactoryConfig) (driver.Factory, error) {
	cfg, err := config.New(DefaultFactoryConfig, cfgs...)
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
	if t.Type != Type {
		return nil, driver.ErrTaskNotHandled
	}
	var cfg Config
	if err := t.Config.Unmarshal(&cfg); err != nil {
		f.reporter.Report(ctx, t, cmdKey, err)
		return nil, err
	}
	prog, err := f.cfg.GetProgram(ctx, cfg.ArcKey, *t.Rack)
	if err != nil {
		f.reporter.Report(ctx, t, cmdKey, err)
		return nil, err
	}
	dataTypes, err := runtime.RetrieveDataTypes(
		ctx,
		f.cfg.DB,
		f.cfg.Channel,
		*prog.Program,
	)
	if err != nil {
		f.reporter.Report(ctx, t, cmdKey, err)
		return nil, err
	}
	arcTask := &impl{
		factoryCfg: f.cfg,
		task:       t,
		cfg:        cfg,
		prog:       prog,
		dataTypes:  dataTypes,
		status:     driver.NewStatusHandler(f.cfg.DB, f.cfg.Status, t),
	}
	// A successful configure writes no status: the start that follows it answers the
	// command, and a "configured" status would answer it first with running false.
	if cfg.AutoStart && cmdKey == driver.NoCommand {
		if err := errors.Combine(arcTask.start(ctx, cmdKey)); err != nil {
			return nil, err
		}
	}
	return arcTask, nil
}

func (f *factory) InitialTasks() []task.Task { return nil }

func (f *factory) Name() string { return "arc" }
