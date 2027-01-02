// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package metrics exposes the load of the Core over the API.
package metrics

import (
	"context"

	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/metrics"
	"github.com/synnaxlabs/synnax/pkg/service/metrics/load"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the metrics API service.
type ServiceConfig struct {
	// Metrics measures the load of the Core.
	//
	// [REQUIRED]
	Metrics *metrics.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Metrics = override.Nil(c.Metrics, other.Metrics)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("metrics", c.Metrics)
	return v.Error()
}

// Service gives API clients the load of the Core.
type Service struct{ internal *metrics.Service }

// NewService creates a metrics API service using the provided configuration(s).
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{internal: cfg.Metrics}, nil
}

// objectID names the metrics as a builtin singleton, so the built-in roles' builtin
// grants control access to them.
var objectID = resource.ID{Type: resource.TypeBuiltin, Key: "metrics"}

// RetrieveLoadRequest is a request for the load of the Core.
type RetrieveLoadRequest struct{}

var _ bind.Named = RetrieveLoadRequest{}

// Named implements bind.Named. It names the metrics.
func (RetrieveLoadRequest) Named() []resource.ID { return []resource.ID{objectID} }

// RetrieveLoad returns the last measure of the load of the Core.
func (s *Service) RetrieveLoad(
	context.Context,
	bind.Snapshot,
	RetrieveLoadRequest,
) (load.Load, error) {
	return s.internal.Load(), nil
}
