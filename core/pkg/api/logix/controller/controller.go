// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package controller serves the Logix controller routes.
package controller

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/logix/controller"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the Logix controller API service.
type ServiceConfig struct {
	// Controller stores and retrieves controllers.
	//
	// [REQUIRED]
	Controller *controller.Service
	// Status retrieves controller statuses.
	//
	// [REQUIRED]
	Status *status.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Controller = override.Nil(c.Controller, other.Controller)
	c.Status = override.Nil(c.Status, other.Status)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("controller", c.Controller)
	v.NotNil("status", c.Status)
	return v.Error()
}

// Service serves the Logix controller routes.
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
	// CreateRequest carries the controllers to create.
	CreateRequest struct {
		// Controllers are the controllers to store. A nil key mints a new one.
		Controllers []controller.Controller `json:"controllers" msgpack:"controllers"`
		// DispatchKey is stamped onto the create broadcasts so the sender skips its
		// echo.
		DispatchKey string `json:"dispatch_key" msgpack:"dispatch_key"`
		// RenameIfTaken gives a controller whose name is taken the first free number,
		// such as "PLC (1)". Without it, a taken name fails the create.
		RenameIfTaken bool `json:"rename_if_taken" msgpack:"rename_if_taken"`
	}
	// CreateResponse carries the created controllers with their keys.
	CreateResponse struct {
		// Controllers are the stored controllers, without their statuses.
		Controllers []controller.Controller `json:"controllers" msgpack:"controllers"`
	}
)

var _ bind.Returns = CreateResponse{}

// Returned implements bind.Returns.
func (r CreateResponse) Returned() []resource.ID {
	return lo.Map(r.Controllers, func(e controller.Controller, _ int) resource.ID {
		return controller.ResourceID(e.Key)
	})
}

// Replay reads back the Logix controllers of a create that carried an idempotency key.
func (s *Service) Replay() bind.Replay[CreateResponse, controller.Key] {
	return bind.Replay[CreateResponse, controller.Key]{
		Index: s.cfg.Controller.Idempotency(),
		Keys: func(res CreateResponse) []controller.Key {
			return lo.Map(
				res.Controllers,
				func(e controller.Controller, _ int) controller.Key { return e.Key },
			)
		},
		Retrieve: func(
			ctx context.Context,
			tx gorp.Tx,
			rec gorp.IdempotencyRecord[controller.Key],
		) (CreateResponse, error) {
			var res CreateResponse
			if err := s.cfg.Controller.NewRetrieve().
				Where(controller.MatchKeys(rec.Keys...)).
				Entries(&res.Controllers).
				Exec(ctx, tx); err != nil {
				return CreateResponse{}, err
			}
			for i := range res.Controllers {
				res.Controllers[i].Status = nil
			}
			return res, nil
		},
	}
}

// Create stores the given controllers.
func (s *Service) Create(
	ctx context.Context,
	tx gorp.Tx,
	req CreateRequest,
) (CreateResponse, error) {
	w := s.cfg.Controller.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		WithRenameIfTaken(req.RenameIfTaken)
	for i := range req.Controllers {
		req.Controllers[i].Status = nil
		if err := w.Create(ctx, &req.Controllers[i]); err != nil {
			return CreateResponse{}, err
		}
	}
	return CreateResponse{Controllers: req.Controllers}, nil
}

// DispatchRequest carries an action sequence to apply to one controller.
type DispatchRequest = actions.DispatchRequest[controller.Key, controller.Action]

// Dispatch applies the action sequence to the controller atomically. Subscribers to
// sy_logix_controller_action_set receive the sequence after the transaction commits.
func (s *Service) Dispatch(
	ctx context.Context,
	tx gorp.Tx,
	req DispatchRequest,
) (struct{}, error) {
	return struct{}{}, s.cfg.Controller.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		Apply(ctx, req.Key, req.Actions...)
}

// DeleteRequest carries the keys of the controllers to delete.
type DeleteRequest struct {
	// Keys selects the controllers to delete.
	Keys []controller.Key `json:"keys" msgpack:"keys"`
}

// Delete removes the given controllers with their statuses.
func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
) (struct{}, error) {
	return struct{}{}, s.cfg.Controller.NewWriter(tx).Delete(ctx, req.Keys...)
}

var _ bind.Named = RetrieveRequest{}

// Named implements bind.Named. It returns the controllers that the top level of Where
// selects by key.
func (r RetrieveRequest) Named() []resource.ID {
	if r.Where == nil {
		return nil
	}
	return bind.Keys(r.Where.Key, controller.ResourceID)
}

// Retrieve returns the controllers that req selects and that the subject can retrieve.
func (s *Service) Retrieve(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	res := RetrieveResponse{Seq: snap.Seq()}
	q, err := ApplyRetrieve(
		req,
		s.cfg.Controller.NewRetrieve().Entries(&res.Controllers),
	)
	if err != nil {
		return RetrieveResponse{}, err
	}
	if err := q.Where(bind.Filter(snap, controller.Match)).Exec(ctx, snap); err != nil {
		return RetrieveResponse{}, err
	}
	if !req.IncludeStatus {
		return res, nil
	}
	ids := lo.Map(res.Controllers, func(c controller.Controller, _ int) resource.ID {
		return c.ResourceID()
	})
	statuses, err := s.cfg.Status.Join[controller.StatusDetails](ctx, snap, ids)
	if err != nil {
		return RetrieveResponse{}, err
	}
	for i, st := range statuses {
		res.Controllers[i].Status = st
	}
	return res, nil
}
