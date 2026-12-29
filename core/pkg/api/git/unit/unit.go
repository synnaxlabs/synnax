// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package unit serves the routes that say how far each unit is behind Git and that push
// the commits of the Core.
package unit

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	"github.com/synnaxlabs/synnax/pkg/service/git/unit"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the Git unit API service.
type ServiceConfig struct {
	// Unit compares the units with Git and pushes.
	//
	// [REQUIRED]
	Unit *unit.Service
	// Remote names the Git remote that a push needs access to.
	//
	// [REQUIRED]
	Remote *remote.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Unit = override.Nil(c.Unit, other.Unit)
	c.Remote = override.Nil(c.Remote, other.Remote)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("unit", c.Unit)
	v.NotNil("remote", c.Remote)
	return v.Error()
}

// Service serves the Git unit routes.
type Service struct {
	cfg ServiceConfig
}

// NewService returns a Service. It returns a validation error when the configuration
// is invalid.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{cfg: cfg}, nil
}

type (
	// RetrieveRequest is a request for every unit that the subject can see.
	RetrieveRequest struct{}
	// RetrieveResponse carries the units.
	RetrieveResponse struct {
		// Units holds each unit that has applied a commit.
		Units []unit.Unit `json:"units" msgpack:"units"`
	}
)

// RetrieveHandler returns the retrieve route on binder. It returns each project that
// has applied a commit and that the subject can retrieve, and the Global tier when it
// has applied one. It waits for the first compare of the units before it opens a
// snapshot, because no write commits while a snapshot is open.
func (s *Service) RetrieveHandler(
	binder *bind.Service,
) freighter.UnaryHandler[RetrieveRequest, RetrieveResponse] {
	return func(ctx context.Context, req RetrieveRequest) (RetrieveResponse, error) {
		units, err := s.cfg.Unit.Retrieve(ctx)
		if err != nil {
			return RetrieveResponse{}, err
		}
		return bind.Read(binder, func(
			_ context.Context,
			snap bind.Snapshot,
			_ RetrieveRequest,
		) (RetrieveResponse, error) {
			visible := func(u unit.Unit, _ int) bool {
				return u.Project == nil || snap.Allowed(project.ResourceID(*u.Project))
			}
			return RetrieveResponse{Units: lo.Filter(units, visible)}, nil
		})(ctx, req)
	}
}

type (
	// PushRequest is a request to push the commits of the Core.
	PushRequest struct{}
	// PushResponse says what became of the push.
	PushResponse struct {
		// Push is the result.
		Push remote.Push `json:"push" msgpack:"push"`
	}
)

// PushHandler returns the push route on binder. It pushes as unit.Service.Push does,
// with the subject as the author. The subject must be a user that can update the Git
// remote. It returns an error wrapping query.ErrNotFound when the Core has no remote.
func (s *Service) PushHandler(
	binder *bind.Service,
) freighter.UnaryHandler[PushRequest, PushResponse] {
	// A push waits for the host, and no write commits while a snapshot is open.
	check := bind.Read(binder, func(
		ctx context.Context,
		snap bind.Snapshot,
		_ PushRequest,
	) (struct{}, error) {
		var r remote.Remote
		if err := s.cfg.Remote.NewRetrieve().Entry(&r).Exec(ctx, snap); err != nil {
			return struct{}{}, err
		}
		if !snap.Rights().Allows(access.ActionUpdate, r.ResourceID()) {
			return struct{}{}, access.Denied(
				auth.GetSubject(ctx), access.ActionUpdate, r.ResourceID(),
			)
		}
		return struct{}{}, nil
	})
	return func(ctx context.Context, req PushRequest) (PushResponse, error) {
		subject := auth.GetSubject(ctx).ID()
		if subject.Type != resource.TypeUser {
			return PushResponse{}, errors.Wrapf(
				validate.ErrValidation, "a %s cannot push to Git", subject.Type,
			)
		}
		by, err := user.KeyFromResourceID(subject)
		if err != nil {
			return PushResponse{}, err
		}
		if _, err = check(ctx, req); err != nil {
			return PushResponse{}, err
		}
		p, err := s.cfg.Unit.Push(ctx, by)
		return PushResponse{Push: p}, err
	}
}
