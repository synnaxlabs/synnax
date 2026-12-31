// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package config holds the configuration that the Core uses to build its API layer.
package config

import (
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// LayerConfig is all required configuration parameters and services necessary to
// instantiate the API.
type LayerConfig struct {
	// Service is the service layer that the API exposes.
	//
	// [REQUIRED]
	Service *service.Layer
	// Distribution is the distribution layer that the API exposes.
	//
	// [REQUIRED]
	Distribution *distribution.Layer
	// Errors encodes the errors that the API sends to clients.
	//
	// [REQUIRED]
	Errors *errors.Codec
	// RootUsername is the username that the Core makes root at each start.
	//
	// [OPTIONAL] - Empty when the Core provisions no root user.
	RootUsername string
	// Installation is the service that runs this Core.
	//
	// [OPTIONAL] - Nil for a Core that does not run as a service.
	Installation *installation.Service
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL]
	alamos.Instrumentation
}

var _ config.Config[LayerConfig] = LayerConfig{}

// Validate implements config.Config.
func (c LayerConfig) Validate() error {
	v := validate.New()
	v.NotNil("service", c.Service)
	v.NotNil("distribution", c.Distribution)
	v.NotNil("errors", c.Errors)
	return v.Error()
}

// Override implements config.Config.
func (c LayerConfig) Override(other LayerConfig) LayerConfig {
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	c.Service = override.Nil(c.Service, other.Service)
	c.Distribution = override.Nil(c.Distribution, other.Distribution)
	c.Errors = override.Nil(c.Errors, other.Errors)
	c.RootUsername = override.String(c.RootUsername, other.RootUsername)
	c.Installation = override.Nil(c.Installation, other.Installation)
	return c
}
