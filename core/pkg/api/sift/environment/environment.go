// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package environment serves the Sift environment routes.
package environment

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the Sift environment API service.
type ServiceConfig struct {
	// Environment stores and retrieves environments.
	//
	// [REQUIRED]
	Environment *environment.Service
	// Status retrieves environment statuses.
	//
	// [REQUIRED]
	Status *status.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Environment = override.Nil(c.Environment, other.Environment)
	c.Status = override.Nil(c.Status, other.Status)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("environment", c.Environment)
	v.NotNil("status", c.Status)
	return v.Error()
}

// Service serves the Sift environment routes.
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
	// CreateRequest carries the environments to create.
	CreateRequest struct {
		// Environments are the environments to store. A nil key mints a new one.
		Environments []environment.Environment `json:"environments" msgpack:"environments"`
		// RenameIfTaken gives an environment whose name is taken the first free number,
		// such as "PLC (1)". Without it, a taken name fails the create.
		RenameIfTaken bool `json:"rename_if_taken" msgpack:"rename_if_taken"`
	}
	// CreateResponse carries the created environments with their keys.
	CreateResponse struct {
		// Environments are the stored environments, without their statuses.
		Environments []environment.Environment `json:"environments" msgpack:"environments"`
	}
)

var _ bind.Returns = CreateResponse{}

// Returned implements bind.Returns.
func (r CreateResponse) Returned() []resource.ID {
	return lo.Map(r.Environments, func(e environment.Environment, _ int) resource.ID {
		return environment.ResourceID(e.Key)
	})
}

// Replay reads back the Sift environments of a create that carried an idempotency key.
func (s *Service) Replay() bind.Replay[CreateResponse, environment.Key] {
	return bind.Replay[CreateResponse, environment.Key]{
		Index: s.cfg.Environment.Idempotency(),
		Keys: func(res CreateResponse) []environment.Key {
			return lo.Map(
				res.Environments,
				func(e environment.Environment, _ int) environment.Key { return e.Key },
			)
		},
		Retrieve: func(
			ctx context.Context,
			tx gorp.Tx,
			rec gorp.IdempotencyRecord[environment.Key],
		) (CreateResponse, error) {
			var res CreateResponse
			if err := s.cfg.Environment.NewRetrieve().
				Where(environment.MatchKeys(rec.Keys...)).
				Entries(&res.Environments).
				Exec(ctx, tx); err != nil {
				return CreateResponse{}, err
			}
			for i := range res.Environments {
				res.Environments[i].Status = nil
			}
			return res, nil
		},
	}
}

// Create stores the given environments.
func (s *Service) Create(
	ctx context.Context,
	tx gorp.Tx,
	req CreateRequest,
) (CreateResponse, error) {
	w := s.cfg.Environment.NewWriter(tx).WithRenameIfTaken(req.RenameIfTaken)
	for i := range req.Environments {
		req.Environments[i].Status = nil
		if err := w.Create(ctx, &req.Environments[i]); err != nil {
			return CreateResponse{}, err
		}
	}
	return CreateResponse{Environments: req.Environments}, nil
}

// DispatchRequest carries an action sequence to apply to one environment.
type DispatchRequest = actions.DispatchRequest[environment.Key, environment.Action]

// Dispatch applies the action sequence to the environment atomically. Subscribers to
// sy_sift_environment_action_set receive the sequence after the transaction commits.
func (s *Service) Dispatch(
	ctx context.Context,
	tx gorp.Tx,
	req DispatchRequest,
) (struct{}, error) {
	return struct{}{}, s.cfg.Environment.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		Apply(ctx, req.Key, req.Actions...)
}

// DeleteRequest carries the keys of the environments to delete.
type DeleteRequest struct {
	// Keys selects the environments to delete.
	Keys []environment.Key `json:"keys" msgpack:"keys"`
}

// Delete removes the given environments with their statuses.
func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
) (struct{}, error) {
	return struct{}{}, s.cfg.Environment.NewWriter(tx).Delete(ctx, req.Keys...)
}

var _ bind.Named = RetrieveRequest{}

// Named implements bind.Named. It returns the environments that the top level of Where
// selects by key.
func (r RetrieveRequest) Named() []resource.ID {
	if r.Where == nil {
		return nil
	}
	return bind.Keys(r.Where.Key, environment.ResourceID)
}

// Retrieve returns the environments that req selects and that the subject can retrieve.
func (s *Service) Retrieve(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	res := RetrieveResponse{Seq: snap.Seq()}
	q, err := ApplyRetrieve(
		req,
		s.cfg.Environment.NewRetrieve().Entries(&res.Environments),
	)
	if err != nil {
		return RetrieveResponse{}, err
	}
	if err := q.Where(bind.Filter(snap, environment.Match)).
		Exec(ctx, snap); err != nil {
		return RetrieveResponse{}, err
	}
	if !req.IncludeStatus {
		return res, nil
	}
	ids := lo.Map(
		res.Environments,
		func(srv environment.Environment, _ int) resource.ID {
			return srv.ResourceID()
		},
	)
	statuses, err := s.cfg.Status.Join[environment.StatusDetails](ctx, snap, ids)
	if err != nil {
		return RetrieveResponse{}, err
	}
	for i, st := range statuses {
		res.Environments[i].Status = st
	}
	return res, nil
}
