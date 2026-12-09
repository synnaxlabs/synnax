// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package connectivity lets clients check that they can reach the Core. A check returns
// the identity of the Core, the state of its license, and the routes that a client can
// safely send again.
package connectivity

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/cluster"
	"github.com/synnaxlabs/synnax/pkg/service/license"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the connectivity API service.
type ServiceConfig struct {
	// Identity names the Core in responses.
	//
	// [REQUIRED]
	Identity cluster.Identity
	// License holds the Core's license.
	//
	// [REQUIRED]
	License *license.Service
	// Replayable returns the routes that a client can safely send again after a
	// transport error.
	//
	// [REQUIRED]
	Replayable func() []bind.Route
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Identity = override.If(
		c.Identity,
		other.Identity,
		other.Identity != cluster.Identity{},
	)
	c.License = override.Nil(c.License, other.License)
	c.Replayable = override.Nil(c.Replayable, other.Replayable)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New("api.connectivity")
	v.Ternary("identity.key", c.Identity.Key == uuid.Nil(), "must be set")
	v.NonZero("identity.host_key", c.Identity.HostKey)
	v.NotNil("license", c.License)
	v.NotNil("replayable", c.Replayable)
	return v.Error()
}

type Service struct {
	identity   cluster.Identity
	license    *license.Service
	replayable func() []bind.Route
}

func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{
		identity:   cfg.Identity,
		license:    cfg.License,
		replayable: cfg.Replayable,
	}, nil
}

// CheckResponse describes the Core and the state of its license.
type CheckResponse struct {
	auth.ClusterInfo
	// License is the state of the Core's license.
	License license.State `json:"license"`
	// ReplayableRoutes are the routes that a client can safely send again after a
	// transport error.
	ReplayableRoutes []bind.Route `json:"replayable_routes"`
}

func (s *Service) Check(context.Context, struct{}) (CheckResponse, error) {
	return CheckResponse{
		ClusterKey:       s.identity.Key.String(),
		NodeVersion:      version.Get(),
		NodeKey:          s.identity.HostKey,
		NodeTime:         telem.Now(),
		License:          s.license.Retrieve().State,
		ReplayableRoutes: s.replayable(),
	}, nil
}
