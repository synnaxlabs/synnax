// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package runtime works out what the stored cleanup rules delete: which channels each
// rule applies to, and which of their samples are due.
package runtime

import (
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/cleanup"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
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
	// Cleanup reads the stored rules.
	//
	// [REQUIRED]
	Cleanup *cleanup.Service
	// Channel reads the channels that a rule can apply to.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Ranger reads the ranges whose data a rule can keep longer.
	//
	// [REQUIRED]
	Ranger *ranger.Service
	// Framer measures the samples that a rule deletes.
	//
	// [REQUIRED]
	Framer *framer.Service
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
	c.Cleanup = override.Nil(c.Cleanup, other.Cleanup)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Ranger = override.Nil(c.Ranger, other.Ranger)
	c.Framer = override.Nil(c.Framer, other.Framer)
	c.Clock = override.Nil(c.Clock, other.Clock)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("cleanup", c.Cleanup)
	v.NotNil("channel", c.Channel)
	v.NotNil("ranger", c.Ranger)
	v.NotNil("framer", c.Framer)
	v.NotNil("clock", c.Clock)
	return v.Error()
}

// Service works out what cleanup rules delete.
type Service struct{ cfg ServiceConfig }

// NewService returns a Service with the given configuration.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{Clock: xtime.Real}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{cfg: cfg}, nil
}
