// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package chassis serves the NI chassis routes.
package chassis

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/ni/chassis"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the NI chassis API service.
type ServiceConfig struct {
	// Chassis stores and retrieves chassis.
	//
	// [REQUIRED]
	Chassis *chassis.Service
	// Status retrieves chassis statuses.
	//
	// [REQUIRED]
	Status *status.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Chassis = override.Nil(c.Chassis, other.Chassis)
	c.Status = override.Nil(c.Status, other.Status)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("chassis", c.Chassis)
	v.NotNil("status", c.Status)
	return v.Error()
}

// Service serves the NI chassis routes.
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
	// CreateRequest carries the chassis to create.
	CreateRequest struct {
		// Chassis are the chassis to store. A nil key mints a new one.
		Chassis []chassis.Chassis `json:"chassis"`
		// DispatchKey is stamped onto the create broadcasts so the sender skips its
		// echo.
		DispatchKey string `json:"dispatch_key"`
		// RenameIfTaken gives a chassis whose name is taken the first free number, such
		// as "PLC (1)". Without it, a taken name fails the create.
		RenameIfTaken bool `json:"rename_if_taken"`
	}
	// CreateResponse carries the created chassis with their keys.
	CreateResponse struct {
		// Chassis are the stored chassis, without their statuses.
		Chassis []chassis.Chassis `json:"chassis"`
	}
)

var _ bind.Returns = CreateResponse{}

// Returned implements bind.Returns.
func (r CreateResponse) Returned() []resource.ID {
	return lo.Map(r.Chassis, func(e chassis.Chassis, _ int) resource.ID {
		return chassis.ResourceID(e.Key)
	})
}

// Replay reads back the NI chassis of a create that carried an idempotency key.
func (s *Service) Replay() bind.Replay[CreateResponse, chassis.Key] {
	return bind.Replay[CreateResponse, chassis.Key]{
		Index: s.cfg.Chassis.Idempotency(),
		Keys: func(res CreateResponse) []chassis.Key {
			return lo.Map(
				res.Chassis,
				func(e chassis.Chassis, _ int) chassis.Key { return e.Key },
			)
		},
		Retrieve: func(
			ctx context.Context,
			tx gorp.Tx,
			rec gorp.IdempotencyRecord[chassis.Key],
		) (CreateResponse, error) {
			var res CreateResponse
			if err := s.cfg.Chassis.NewRetrieve().
				Where(chassis.MatchKeys(rec.Keys...)).
				Entries(&res.Chassis).
				Exec(ctx, tx); err != nil {
				return CreateResponse{}, err
			}
			for i := range res.Chassis {
				res.Chassis[i].Status = nil
			}
			return res, nil
		},
	}
}

// Create stores the given chassis.
func (s *Service) Create(
	ctx context.Context,
	tx gorp.Tx,
	req CreateRequest,
) (CreateResponse, error) {
	w := s.cfg.Chassis.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		WithRenameIfTaken(req.RenameIfTaken)
	for i := range req.Chassis {
		req.Chassis[i].Status = nil
		if err := w.Create(ctx, &req.Chassis[i]); err != nil {
			return CreateResponse{}, err
		}
	}
	return CreateResponse{Chassis: req.Chassis}, nil
}

var _ bind.Named = RetrieveRequest{}

// Named implements bind.Named. It returns the chassis that the top level of Where
// selects by key.
func (r RetrieveRequest) Named() []resource.ID {
	if r.Where == nil {
		return nil
	}
	return bind.Keys(r.Where.Key, chassis.ResourceID)
}

// Retrieve returns the chassis that req selects and that the subject can retrieve.
func (s *Service) Retrieve(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	res := RetrieveResponse{Seq: snap.Seq()}
	q, err := ApplyRetrieve(req, s.cfg.Chassis.NewRetrieve().Entries(&res.Chassis))
	if err != nil {
		return RetrieveResponse{}, err
	}
	if err := q.Where(bind.Filter(snap, chassis.Match)).Exec(ctx, snap); err != nil {
		return RetrieveResponse{}, err
	}
	if !req.IncludeStatus {
		return res, nil
	}
	ids := lo.Map(res.Chassis, func(c chassis.Chassis, _ int) resource.ID {
		return c.ResourceID()
	})
	statuses, err := s.cfg.Status.Join[chassis.StatusDetails](ctx, snap, ids)
	if err != nil {
		return RetrieveResponse{}, err
	}
	for i, st := range statuses {
		res.Chassis[i].Status = st
	}
	return res, nil
}

// DispatchRequest carries an action sequence to apply to one chassis.
type DispatchRequest = actions.DispatchRequest[chassis.Key, chassis.Action]

// DispatchResponse is the response to a dispatch. Its actions are always empty, as
// the Core adds none.
type DispatchResponse = actions.DispatchResponse[chassis.Action]

// Dispatch applies the action sequence to the chassis atomically. Subscribers to
// sy_ni_chassis_action_set receive the sequence after the transaction commits.
func (s *Service) Dispatch(
	ctx context.Context,
	tx gorp.Tx,
	req DispatchRequest,
) (DispatchResponse, error) {
	return actions.NoneAdded[chassis.Action](
		s.cfg.Chassis.NewWriter(tx).
			WithDispatchKey(req.DispatchKey).
			Apply(ctx, req.Key, req.Actions...),
	)
}

// DeleteRequest carries the keys of the chassis to delete.
type DeleteRequest struct {
	// Keys selects the chassis to delete.
	Keys []chassis.Key `json:"keys"`
}

// Delete removes the given chassis with their modules and statuses.
func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
) (struct{}, error) {
	return struct{}{}, s.cfg.Chassis.NewWriter(tx).Delete(ctx, req.Keys...)
}
