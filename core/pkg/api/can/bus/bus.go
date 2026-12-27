// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package bus serves the CAN bus routes.
package bus

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/can/bus"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the CAN bus API service.
type ServiceConfig struct {
	// Bus stores and retrieves buses.
	//
	// [REQUIRED]
	Bus *bus.Service
	// Status retrieves bus statuses.
	//
	// [REQUIRED]
	Status *status.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Bus = override.Nil(c.Bus, other.Bus)
	c.Status = override.Nil(c.Status, other.Status)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("bus", c.Bus)
	v.NotNil("status", c.Status)
	return v.Error()
}

// Service serves the CAN bus routes.
type Service struct {
	cfg ServiceConfig
}

// NewService returns a Service. It returns a validation error when the configuration is
// invalid.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{cfg: cfg}, nil
}

type (
	// CreateRequest carries the buses to create.
	CreateRequest struct {
		// Buses are the buses to store. A nil key mints a new one.
		Buses []bus.Bus `json:"buses" msgpack:"buses"`
		// DispatchKey is stamped onto the create broadcasts so the sender skips its
		// echo.
		DispatchKey string `json:"dispatch_key" msgpack:"dispatch_key"`
		// RenameIfTaken gives a bus whose name is taken the first free number, such as
		// "PLC (1)". Without it, a taken name fails the create.
		RenameIfTaken bool `json:"rename_if_taken" msgpack:"rename_if_taken"`
	}
	// CreateResponse carries the created buses with their keys.
	CreateResponse struct {
		// Buses are the stored buses, without their statuses.
		Buses []bus.Bus `json:"buses" msgpack:"buses"`
	}
)

// Create stores the given buses.
func (s *Service) Create(
	ctx context.Context,
	tx gorp.Tx,
	req CreateRequest,
) (CreateResponse, error) {
	w := s.cfg.Bus.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		WithRenameIfTaken(req.RenameIfTaken)
	for i := range req.Buses {
		req.Buses[i] = withoutStatus(req.Buses[i])
		if err := w.Create(ctx, &req.Buses[i]); err != nil {
			return CreateResponse{}, err
		}
	}
	return CreateResponse{Buses: req.Buses}, nil
}

var _ bind.Named = RetrieveRequest{}

// Named implements bind.Named. It returns the buses that the top level of Where selects
// by key.
func (r RetrieveRequest) Named() []resource.ID {
	if r.Where == nil {
		return nil
	}
	return bind.Keys(r.Where.Key, bus.ResourceID)
}

// Retrieve returns the buses that req selects and that the subject can retrieve.
func (s *Service) Retrieve(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	res := RetrieveResponse{Seq: snap.Seq()}
	q, err := ApplyRetrieve(req, s.cfg.Bus.NewRetrieve().Entries(&res.Buses))
	if err != nil {
		return RetrieveResponse{}, err
	}
	if err := q.Where(bind.Filter(snap, bus.Match)).Exec(ctx, snap); err != nil {
		return RetrieveResponse{}, err
	}
	if !req.IncludeStatus {
		return res, nil
	}
	ids := lo.Map(res.Buses, func(p bus.Bus, _ int) resource.ID {
		return p.ResourceID()
	})
	statuses, err := s.cfg.Status.Join[bus.StatusDetails](ctx, snap, ids)
	if err != nil {
		return RetrieveResponse{}, err
	}
	for i, st := range statuses {
		res.Buses[i].Status = st
	}
	return res, nil
}

// withoutStatus drops a status the client sent, because the Core owns each status.
func withoutStatus(p bus.Bus) bus.Bus {
	p.Status = nil
	return p
}

// DispatchRequest carries an action sequence to apply to one bus.
type DispatchRequest = actions.DispatchRequest[bus.Key, bus.Action]

// Dispatch applies the action sequence to the bus atomically. Subscribers to the bus
// action signals receive the sequence after the transaction commits.
func (s *Service) Dispatch(
	ctx context.Context,
	tx gorp.Tx,
	req DispatchRequest,
) (struct{}, error) {
	return struct{}{}, s.cfg.Bus.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		Apply(ctx, req.Key, req.Actions...)
}

// DeleteRequest carries the keys of the buses to delete.
type DeleteRequest struct {
	// Keys selects the buses to delete.
	Keys []bus.Key `json:"keys" msgpack:"keys"`
}

// Delete removes the given buses with their statuses.
func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
) (struct{}, error) {
	return struct{}{}, s.cfg.Bus.NewWriter(tx).Delete(ctx, req.Keys...)
}
