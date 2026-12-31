// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package runtime applies the stored retention rules: it works out which channels each
// rule applies to and which of their samples are due, and deletes those each hour.
package runtime

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/retention"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for a Service.
type ServiceConfig struct {
	// DB holds the rules, the channels, and the ranges.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Retention reads the stored rules.
	//
	// [REQUIRED]
	Retention *retention.Service
	// Channel reads the channels that a rule can apply to.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Ranger reads the ranges whose data a rule can keep longer.
	//
	// [REQUIRED]
	Ranger *ranger.Service
	// Framer measures and deletes samples.
	//
	// [REQUIRED]
	Framer *framer.Service
	// Status stores the status of each rule.
	//
	// [REQUIRED]
	Status *status.Service
	// Needs returns the stored data that a part of the Core has not read yet. A pass
	// leaves that data in place.
	//
	// [REQUIRED]
	Needs func(ctx context.Context) ([]Need, error)
	// DiskFull reports whether the disk is too full to save samples. A pass then
	// deletes also what Needs returns.
	//
	// [REQUIRED]
	DiskFull func() bool
	// Clock gives the time that the age of a sample counts from.
	//
	// [OPTIONAL] - Defaults to the system clock.
	Clock xtime.Clock
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.DB = override.Nil(c.DB, other.DB)
	c.Retention = override.Nil(c.Retention, other.Retention)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Ranger = override.Nil(c.Ranger, other.Ranger)
	c.Framer = override.Nil(c.Framer, other.Framer)
	c.Status = override.Nil(c.Status, other.Status)
	c.Needs = override.Nil(c.Needs, other.Needs)
	c.DiskFull = override.Nil(c.DiskFull, other.DiskFull)
	c.Clock = override.Nil(c.Clock, other.Clock)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("retention", c.Retention)
	v.NotNil("channel", c.Channel)
	v.NotNil("ranger", c.Ranger)
	v.NotNil("framer", c.Framer)
	v.NotNil("status", c.Status)
	v.NotNil("needs", c.Needs)
	v.NotNil("disk_full", c.DiskFull)
	v.NotNil("clock", c.Clock)
	return v.Error()
}

// Service works out what retention rules delete, and deletes it while Run runs.
type Service struct {
	cfg ServiceConfig
	// recent holds what the last passes did, by rule. Only Run uses it.
	recent map[retention.Key]recent
}

// NewService returns a Service with the given configuration.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{Clock: xtime.Real}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{cfg: cfg, recent: make(map[retention.Key]recent)}, nil
}
