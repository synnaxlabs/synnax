// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package start

import (
	"time"

	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// driverConfig holds the settings of the embedded Driver of a Core.
type driverConfig struct {
	noDriver             *bool
	enabledIntegrations  []string
	disabledIntegrations []string
	taskOpTimeout        time.Duration
	taskPollInterval     time.Duration
	taskShutdownTimeout  time.Duration
	taskWorkerCount      uint8
}

var _ config.Config[driverConfig] = driverConfig{}

func (c driverConfig) Validate() error {
	v := validate.New()
	v.NotNil("no_driver", c.noDriver)
	v.NonZero("task_op_timeout", c.taskOpTimeout)
	v.NonZero("task_poll_interval", c.taskPollInterval)
	v.NonZero("task_shutdown_timeout", c.taskShutdownTimeout)
	v.NonZero("task_worker_count", c.taskWorkerCount)
	v.Ternary(
		"enable_integrations",
		len(c.enabledIntegrations) > 0 && len(c.disabledIntegrations) > 0,
		"cannot be used with disable_integrations",
	)
	checkIntegrations(v, "enable_integrations", c.enabledIntegrations)
	checkIntegrations(v, "disable_integrations", c.disabledIntegrations)
	return v.Error()
}

func (c driverConfig) Override(other driverConfig) driverConfig {
	return driverConfig{
		noDriver: override.Nil(c.noDriver, other.noDriver),
		enabledIntegrations: override.Slice(
			c.enabledIntegrations,
			other.enabledIntegrations,
		),
		disabledIntegrations: override.Slice(
			c.disabledIntegrations,
			other.disabledIntegrations,
		),
		taskOpTimeout: override.Numeric(c.taskOpTimeout, other.taskOpTimeout),
		taskPollInterval: override.Numeric(
			c.taskPollInterval,
			other.taskPollInterval,
		),
		taskShutdownTimeout: override.Numeric(
			c.taskShutdownTimeout,
			other.taskShutdownTimeout,
		),
		taskWorkerCount: override.Numeric(c.taskWorkerCount, other.taskWorkerCount),
	}
}
