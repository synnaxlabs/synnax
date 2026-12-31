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
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"sync"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/cluster"
	"github.com/synnaxlabs/synnax/pkg/service/core"
	"github.com/synnaxlabs/synnax/pkg/service/license"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// ServiceConfig is the configuration for the connectivity API service.
type ServiceConfig struct {
	// DB holds the name of the Core.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Identity holds the keys of the Core in responses.
	//
	// [REQUIRED]
	Identity cluster.Identity
	// Core reads the name of the Core and the key of its store.
	//
	// [REQUIRED]
	Core *core.Service
	// License holds the Core's license.
	//
	// [REQUIRED]
	License *license.Service
	// Replayable returns the routes that a client can safely send again after a
	// transport error.
	//
	// [REQUIRED]
	Replayable func() []bind.Route
	// Large returns the routes that take larger requests than the others.
	//
	// [REQUIRED]
	Large func() []bind.LargeRoute
	// Instrumentation logs the reads of the name that fail.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.DB = override.Nil(c.DB, other.DB)
	c.Identity = override.If(
		c.Identity,
		other.Identity,
		other.Identity != cluster.Identity{},
	)
	c.Core = override.Nil(c.Core, other.Core)
	c.License = override.Nil(c.License, other.License)
	c.Replayable = override.Nil(c.Replayable, other.Replayable)
	c.Large = override.Nil(c.Large, other.Large)
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.Ternary("identity.key", c.Identity.Key == uuid.Nil(), "must be set")
	v.NonZero("identity.host_key", c.Identity.HostKey)
	v.NotNil("core", c.Core)
	v.NotNil("license", c.License)
	v.NotNil("replayable", c.Replayable)
	v.NotNil("large", c.Large)
	return v.Error()
}

type Service struct {
	alamos.Instrumentation
	db         *gorp.DB
	identity   cluster.Identity
	core       *core.Service
	license    *license.Service
	replayable func() []bind.Route
	large      func() []bind.LargeRoute
	replay     struct {
		once   sync.Once
		routes []bind.Route
		large  []bind.LargeRoute
		hash   string
	}
}

func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{
		Instrumentation: cfg.Instrumentation,
		db:              cfg.DB,
		identity:        cfg.Identity,
		core:            cfg.Core,
		license:         cfg.License,
		replayable:      cfg.Replayable,
		large:           cfg.Large,
	}, nil
}

// CheckRequest is a request to check the connection to the Core.
type CheckRequest struct {
	// ReplayableHash is the hash of the replayable and large routes that the client
	// holds. The Core sends its routes only when this hash differs from its own.
	ReplayableHash string `json:"replayable_hash" msgpack:"replayable_hash"`
}

// CheckResponse describes the Core and the state of its license.
type CheckResponse struct {
	auth.ClusterInfo
	// Name is the name of the Core. It is left out when nobody has given it one, and
	// when the Core cannot read it.
	Name string `json:"name,omitempty"`
	// StoreKey is the key of the store that holds the samples of the Core. A Core that
	// starts without its samples, such as one that was rebuilt from a backup, has a new
	// one.
	StoreKey string `json:"store_key"`
	// License is the state of the Core's license.
	License license.State `json:"license"`
	// ReplayableRoutes are the routes that a client can safely send again after a
	// transport error. They are left out when the request held the current hash.
	ReplayableRoutes []bind.Route `json:"replayable_routes,omitempty"`
	// LargeRoutes are the routes that take larger requests than the others. They are
	// left out when the request held the current hash.
	LargeRoutes []bind.LargeRoute `json:"large_routes,omitempty"`
	// ReplayableHash is the hash of the Core's replayable and large routes.
	ReplayableHash string `json:"replayable_hash"`
}

func (s *Service) Check(ctx context.Context, req CheckRequest) (CheckResponse, error) {
	name, _, err := s.core.Name(ctx, s.db)
	if err != nil {
		// A client takes a failed check for a Core that is down.
		s.L.Warn("failed to read the name of the Core", zap.Error(err))
	}
	// Every route is bound before the Core serves its first check, and the list does
	// not change after that.
	s.replay.once.Do(func() {
		s.replay.routes = s.replayable()
		s.replay.large = s.large()
		s.replay.hash = hashRoutes(s.replay.routes, s.replay.large)
	})
	res := CheckResponse{
		ClusterKey:     s.identity.Key.String(),
		NodeVersion:    version.Get(),
		NodeKey:        s.identity.HostKey,
		NodeTime:       telem.Now(),
		Name:           name,
		StoreKey:       s.core.StoreKey(),
		License:        s.license.Retrieve().State,
		ReplayableHash: s.replay.hash,
	}
	if req.ReplayableHash != s.replay.hash {
		res.ReplayableRoutes = s.replay.routes
		res.LargeRoutes = s.replay.large
	}
	return res, nil
}

func hashRoutes(routes []bind.Route, large []bind.LargeRoute) string {
	h := sha256.New()
	for _, r := range routes {
		h.Write([]byte(r.Path))
		if r.Keyed {
			h.Write([]byte{1})
		} else {
			h.Write([]byte{0})
		}
	}
	for _, r := range large {
		h.Write([]byte(r.Path))
		h.Write(binary.BigEndian.AppendUint64(nil, uint64(r.SizeLimit)))
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}
