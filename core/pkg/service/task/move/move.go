// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package move puts the channels of tasks at other addresses, on the same device or on
// another one, and takes channels from some tasks for another. A channel stays the same
// channel: only the task configs that read or write it change.
package move

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	xconfig "github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for a Service.
type ServiceConfig struct {
	// DB finds the tasks that use a channel or a device.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Task stores the tasks.
	//
	// [REQUIRED]
	Task *task.Service
	// Configs holds the config store of each task type.
	//
	// [REQUIRED]
	Configs config.Registry
	// Names returns the name of each resource, as resource.Service.Names does.
	//
	// [REQUIRED]
	Names func(context.Context, gorp.Snapshot, []resource.ID) ([]string, error)
	// Named finds the devices with a name, as resource.Service.Named does.
	//
	// [REQUIRED]
	Named func(
		context.Context,
		gorp.Snapshot,
		resource.Type,
		string,
	) ([]resource.ID, error)
	// Status tells which tasks run.
	//
	// [REQUIRED]
	Status *status.Service
}

var _ xconfig.Config[ServiceConfig] = ServiceConfig{}

// Override implements xconfig.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.DB = override.Nil(c.DB, other.DB)
	c.Task = override.Nil(c.Task, other.Task)
	if !other.Configs.IsZero() {
		c.Configs = other.Configs
	}
	c.Names = override.Nil(c.Names, other.Names)
	c.Named = override.Nil(c.Named, other.Named)
	c.Status = override.Nil(c.Status, other.Status)
	return c
}

// Validate implements xconfig.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("task", c.Task)
	v.Ternary("configs", c.Configs.IsZero(), "must be set")
	v.NotNil("names", c.Names)
	v.NotNil("named", c.Named)
	v.NotNil("status", c.Status)
	return v.Error()
}

// Service moves channels.
type Service struct{ cfg ServiceConfig }

// NewService returns a Service with the given configuration.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := xconfig.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{cfg: cfg}, nil
}

// NewWriter returns a Writer that works in tx. Its errors and results name only the
// records that visible allows, or every record when visible is nil.
func (s *Service) NewWriter(tx gorp.Tx, visible func(resource.ID) bool) Writer {
	return Writer{svc: s, tx: tx, visible: visible}
}

// Spot is an address of a device.
type Spot struct {
	// Device is the device.
	Device resource.ID `json:"device"`
	// Address names the place on Device, as config.Point does.
	Address string `json:"address"`
}

// Change moves one channel. The other channels of its config entry, such as the state
// of an output, move with it.
type Change struct {
	// Channel is the channel.
	Channel channel.Key `json:"channel"`
	// To is the address that the channel goes to. A number alone is enough for a port
	// that has one, such as "9" for AIN9.
	To string `json:"to"`
	// Device is the key or the name of the device that has To. It has the type of the
	// one that the channel leaves, which is the default.
	//
	// [OPTIONAL]
	Device string `json:"device"`
	// From is the address that the channel leaves, when tasks use it at several.
	//
	// [OPTIONAL]
	From string `json:"from"`
	// FromDevice is the key or the name of the device that the channel leaves, when
	// tasks use it on several.
	//
	// [OPTIONAL]
	FromDevice string `json:"from_device"`
	// Task is the task that the channel joins. When it is nil, the channel stays in its
	// task if that can use the device. Otherwise it joins the one task that uses the
	// device. When none does, the task changes its device if all its channels move
	// there, or a new task with the same settings gets the channels that do.
	//
	// [OPTIONAL]
	Task *task.Key `json:"task"`
}

// Place is where a task uses a channel.
type Place struct {
	Spot
	// DeviceName is the name of the device. Empty when the entry had no device, or when
	// the Writer may not name it.
	DeviceName string `json:"device_name"`
	// Task is the task.
	Task task.Key `json:"task"`
	// TaskName is the name of the task.
	TaskName string `json:"task_name"`
}

// Moved is a config entry that changed its place.
type Moved struct {
	// Channels are the channels of the entry.
	Channels channel.Keys `json:"channels"`
	// From is where the entry was.
	From Place `json:"from"`
	// To is where the entry is.
	To Place `json:"to"`
}

// Need is a channel whose reading depends on another port that the changes affect, such
// as the cold junction of a thermocouple or the terminal of a counter. The changes keep
// that port as it was.
type Need struct {
	// Channel is the channel.
	Channel channel.Key `json:"channel"`
	// Address is the other port.
	Address string `json:"address"`
}

// Adjusted is a loss that some channels have at their new address.
type Adjusted struct {
	// Channels are the channels.
	Channels channel.Keys `json:"channels"`
	// Note is the loss, as config.Fit gives it.
	Note string `json:"note"`
}

// Result is what a Writer changed.
type Result struct {
	// Moved holds the entries of the changes in their order, without the ones that were
	// there already, then the entries that swapped with them.
	Moved []Moved `json:"moved"`
	// Created holds the new tasks.
	Created []task.Key `json:"created"`
	// Emptied holds the tasks that lost their last entry.
	Emptied []task.Key `json:"emptied"`
	// AllOff holds the tasks whose entries are now all switched off.
	AllOff []task.Key `json:"all_off"`
	// Adjusted holds what channels lose, one for each kind of loss.
	Adjusted []Adjusted `json:"adjusted"`
	// ClearedTares holds the channels whose tare ends, because their task, device, or
	// port changed, or a setting such as their range, or they are now switched off.
	ClearedTares channel.Keys `json:"cleared_tares"`
	// Needs holds the channels to check.
	Needs []Need `json:"needs"`
	// Stop holds the running tasks of Emptied and AllOff, and those that give an
	// entry or an address to a task before them in Deploy. The change takes effect once
	// each one stops, and then each task of Deploy starts.
	Stop []task.Key `json:"stop"`
	// Deploy holds the changed tasks that run, and those that took an entry from one
	// that runs.
	Deploy []task.Key `json:"deploy"`
}
