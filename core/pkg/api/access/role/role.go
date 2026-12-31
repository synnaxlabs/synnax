// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package role exposes access control roles to clients of the Core API.
package role

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	rbacrole "github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the role API service.
type ServiceConfig struct {
	// RBAC stores and retrieves roles.
	//
	// [REQUIRED]
	RBAC *rbac.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.RBAC = override.Nil(c.RBAC, other.RBAC)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("rbac", c.RBAC)
	return v.Error()
}

// Service creates, retrieves, deletes, and assigns roles.
type Service struct{ internal *rbac.Service }

// NewService opens a Service. It returns an error if the configuration is invalid.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{internal: cfg.RBAC}, nil
}

const allowInternal = false

type (
	// CreateRequest holds the roles to create.
	CreateRequest struct {
		Roles []rbacrole.Role `json:"roles"`
		// DispatchKey is stamped onto the create broadcasts so the sender skips its
		// echo.
		DispatchKey string `json:"dispatch_key"`
		// RenameIfTaken gives a role whose name is taken the first free number, such as
		// "Overview (1)". Without it, a taken name fails the create.
		RenameIfTaken bool `json:"rename_if_taken"`
	}
	// CreateResponse holds the created roles.
	CreateResponse struct {
		Roles []rbacrole.Role `json:"roles"`
	}
)

var _ bind.Returns = CreateResponse{}

// Returned implements bind.Returns.
func (r CreateResponse) Returned() []resource.ID {
	return lo.Map(r.Roles, func(e rbacrole.Role, _ int) resource.ID {
		return rbacrole.ResourceID(e.Key)
	})
}

// Replay reads back the roles of a create that carried an idempotency key.
func (s *Service) Replay() bind.Replay[CreateResponse, rbacrole.Key] {
	return bind.Replay[CreateResponse, rbacrole.Key]{
		Index: s.internal.Role.Idempotency(),
		Keys: func(res CreateResponse) []rbacrole.Key {
			return lo.Map(
				res.Roles,
				func(e rbacrole.Role, _ int) rbacrole.Key { return e.Key },
			)
		},
		Retrieve: func(
			ctx context.Context,
			tx gorp.Tx,
			rec gorp.IdempotencyRecord[rbacrole.Key],
		) (CreateResponse, error) {
			var res CreateResponse
			if err := s.internal.Role.NewRetrieve().
				Where(rbacrole.MatchKeys(rec.Keys...)).
				Entries(&res.Roles).
				Exec(ctx, tx); err != nil {
				return CreateResponse{}, err
			}
			return res, nil
		},
	}
}

// Create creates the roles in the request. It returns a validation error when a role
// with one of their keys exists.
func (s *Service) Create(
	ctx context.Context,
	tx gorp.Tx,
	req CreateRequest,
) (CreateResponse, error) {
	w := s.internal.Role.NewWriter(tx, allowInternal).
		WithDispatchKey(req.DispatchKey).
		WithRenameIfTaken(req.RenameIfTaken)
	if err := w.CreateMany(ctx, &req.Roles); err != nil {
		return CreateResponse{}, err
	}
	return CreateResponse{Roles: req.Roles}, nil
}

var _ bind.Named = RetrieveRequest{}

// Named implements bind.Named. It returns the roles that the top level of Where selects
// by key.
func (r RetrieveRequest) Named() []resource.ID {
	if r.Where == nil {
		return nil
	}
	return bind.Keys(r.Where.Key, rbacrole.ResourceID)
}

// Retrieve returns the roles that req selects and that the subject can retrieve.
func (s *Service) Retrieve(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	res := RetrieveResponse{Seq: snap.Seq()}
	q, err := ApplyRetrieve(req, s.internal.Role.NewRetrieve().Entries(&res.Roles))
	if err != nil {
		return RetrieveResponse{}, err
	}
	if err = q.Where(bind.Filter(snap, rbacrole.Match)).Exec(ctx, snap); err != nil {
		return RetrieveResponse{}, err
	}
	return res, nil
}

// DeleteRequest holds the keys of the roles to delete.
type DeleteRequest struct {
	Keys []rbacrole.Key `json:"keys"`
}

// Delete deletes the roles in the request and their policies.
func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
) (struct{}, error) {
	w := s.internal.Role.NewWriter(tx, allowInternal)
	for _, key := range req.Keys {
		if err := w.Delete(ctx, key); err != nil {
			return struct{}{}, err
		}
	}
	return struct{}{}, nil
}
