// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package driver

import (
	"context"
	"time"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/node"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

type Config struct {
	// Factories are the factories for creating tasks.
	//
	// [REQUIRED]
	Factories []Factory
	// HostKey is the key of the host node.
	//
	// [REQUIRED]
	HostKey node.Key
	// DB is the Gorp database for observing task changes.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Rack is the rack service for creating/managing racks.
	//
	// [REQUIRED]
	Rack *rack.Service
	// RackKey is the key of the Core's rack, which runs the tasks of the Driver.
	//
	// [REQUIRED]
	RackKey rack.Key
	// Task is the task service for managing tasks.
	//
	// [REQUIRED]
	Task *task.Service
	// Framer is the framer service for streaming commands.
	//
	// [REQUIRED]
	Framer *framer.Service
	// Channel is the channel service for retrieving command channels.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Status is the status service for task status updates.
	//
	// [REQUIRED]
	Status *status.Service
	// HeartbeatInterval is the interval at which the Driver reports its health.
	//
	// [OPTIONAL] - Defaults to 1 s.
	HeartbeatInterval time.Duration
	// TaskTimeout is the maximum duration for task operations (configure, exec).
	//
	// [OPTIONAL] - Defaults to 30 s.
	TaskTimeout time.Duration
	// StopTimeout is the longest that StopTasks waits for the tasks to stop.
	//
	// [OPTIONAL] - Defaults to 10 s.
	StopTimeout time.Duration
	// Slots returns the ChannelSlots of a task, which the driver sets before it hands
	// the task to a factory. With none, a task writes each channel in the unit that the
	// channel has.
	//
	// [OPTIONAL]
	Slots func(context.Context, gorp.Snapshot, task.Task) ([]task.ChannelSlot, error)
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL]
	alamos.Instrumentation
}

var (
	_             config.Config[Config] = Config{}
	DefaultConfig                       = Config{
		HeartbeatInterval: 1 * time.Second,
		TaskTimeout:       30 * time.Second,
		StopTimeout:       10 * time.Second,
	}
)

func (c Config) Override(other Config) Config {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Rack = override.Nil(c.Rack, other.Rack)
	c.RackKey = override.Numeric(c.RackKey, other.RackKey)
	c.Task = override.Nil(c.Task, other.Task)
	c.Framer = override.Nil(c.Framer, other.Framer)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Status = override.Nil(c.Status, other.Status)
	c.Factories = override.Slice(c.Factories, other.Factories)
	c.HostKey = override.Numeric(c.HostKey, other.HostKey)
	c.HeartbeatInterval = override.Numeric(c.HeartbeatInterval, other.HeartbeatInterval)
	c.TaskTimeout = override.Numeric(c.TaskTimeout, other.TaskTimeout)
	c.StopTimeout = override.Numeric(c.StopTimeout, other.StopTimeout)
	c.Slots = override.Nil(c.Slots, other.Slots)
	return c
}

// Validate implements config.Config.
func (c Config) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("rack", c.Rack)
	v.NonZero("rack_key", c.RackKey)
	v.NotNil("task", c.Task)
	v.NotNil("framer", c.Framer)
	v.NotNil("channel", c.Channel)
	v.NotNil("status", c.Status)
	v.NotEmptySlice("factories", c.Factories)
	v.NonZero("host_key", c.HostKey)
	v.Positive("stop_timeout", c.StopTimeout)
	return v.Error()
}
