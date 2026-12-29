// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package master serves the EtherCAT master routes.
package master

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the EtherCAT master API service.
type ServiceConfig struct {
	// Master stores and retrieves masters.
	//
	// [REQUIRED]
	Master *master.Service
	// Status retrieves master statuses.
	//
	// [REQUIRED]
	Status *status.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Master = override.Nil(c.Master, other.Master)
	c.Status = override.Nil(c.Status, other.Status)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("master", c.Master)
	v.NotNil("status", c.Status)
	return v.Error()
}

// Service serves the EtherCAT master routes.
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
	// CreateRequest carries the masters to create.
	CreateRequest struct {
		// Masters are the masters to store. A nil key mints a new one.
		Masters []master.Master `json:"masters" msgpack:"masters"`
		// DispatchKey is stamped onto the create broadcasts so the sender skips its
		// echo.
		DispatchKey string `json:"dispatch_key" msgpack:"dispatch_key"`
		// RenameIfTaken gives a master whose name is taken the first free number, such
		// as "PLC (1)". Without it, a taken name fails the create.
		RenameIfTaken bool `json:"rename_if_taken" msgpack:"rename_if_taken"`
	}
	// CreateResponse carries the created masters with their keys.
	CreateResponse struct {
		// Masters are the stored masters, without their statuses.
		Masters []master.Master `json:"masters" msgpack:"masters"`
	}
)

var _ bind.Returns = CreateResponse{}

// Returned implements bind.Returns.
func (r CreateResponse) Returned() []resource.ID {
	return lo.Map(r.Masters, func(e master.Master, _ int) resource.ID {
		return master.ResourceID(e.Key)
	})
}

// Replay reads back the EtherCAT masters of a create that carried an idempotency key.
func (s *Service) Replay() bind.Replay[CreateResponse, master.Key] {
	return bind.Replay[CreateResponse, master.Key]{
		Index: s.cfg.Master.Idempotency(),
		Keys: func(res CreateResponse) []master.Key {
			return lo.Map(
				res.Masters,
				func(e master.Master, _ int) master.Key { return e.Key },
			)
		},
		Retrieve: func(
			ctx context.Context,
			tx gorp.Tx,
			rec gorp.IdempotencyRecord[master.Key],
		) (CreateResponse, error) {
			var res CreateResponse
			if err := s.cfg.Master.NewRetrieve().
				Where(master.MatchKeys(rec.Keys...)).
				Entries(&res.Masters).
				Exec(ctx, tx); err != nil {
				return CreateResponse{}, err
			}
			for i := range res.Masters {
				res.Masters[i].Status = nil
			}
			return res, nil
		},
	}
}

// Create stores the given masters.
func (s *Service) Create(
	ctx context.Context,
	tx gorp.Tx,
	req CreateRequest,
) (CreateResponse, error) {
	w := s.cfg.Master.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		WithRenameIfTaken(req.RenameIfTaken)
	for i := range req.Masters {
		req.Masters[i].Status = nil
		if err := w.Create(ctx, &req.Masters[i]); err != nil {
			return CreateResponse{}, err
		}
	}
	return CreateResponse{Masters: req.Masters}, nil
}

var _ bind.Named = RetrieveRequest{}

// Named implements bind.Named. It returns the masters that the top level of Where
// selects by key.
func (r RetrieveRequest) Named() []resource.ID {
	if r.Where == nil {
		return nil
	}
	return bind.Keys(r.Where.Key, master.ResourceID)
}

// Retrieve returns the masters that req selects and that the subject can retrieve.
func (s *Service) Retrieve(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	res := RetrieveResponse{Seq: snap.Seq()}
	q, err := ApplyRetrieve(req, s.cfg.Master.NewRetrieve().Entries(&res.Masters))
	if err != nil {
		return RetrieveResponse{}, err
	}
	if err := q.Where(bind.Filter(snap, master.Match)).Exec(ctx, snap); err != nil {
		return RetrieveResponse{}, err
	}
	if !req.IncludeStatus {
		return res, nil
	}
	ids := lo.Map(res.Masters, func(m master.Master, _ int) resource.ID {
		return m.ResourceID()
	})
	statuses, err := s.cfg.Status.Join[master.StatusDetails](ctx, snap, ids)
	if err != nil {
		return RetrieveResponse{}, err
	}
	for i, st := range statuses {
		res.Masters[i].Status = st
	}
	return res, nil
}

// DispatchRequest carries an action sequence to apply to one master.
type DispatchRequest = actions.DispatchRequest[master.Key, master.Action]

// DispatchResponse is the response to a dispatch. Its actions are always empty, as
// the Core adds none.
type DispatchResponse = actions.DispatchResponse[master.Action]

// Dispatch applies the action sequence to the master atomically. Subscribers to
// sy_ethercat_master_action_set receive the sequence after the transaction commits.
func (s *Service) Dispatch(
	ctx context.Context,
	tx gorp.Tx,
	req DispatchRequest,
) (DispatchResponse, error) {
	return actions.NoneAdded[master.Action](
		s.cfg.Master.NewWriter(tx).
			WithDispatchKey(req.DispatchKey).
			Apply(ctx, req.Key, req.Actions...),
	)
}

// DeleteRequest carries the keys of the masters to delete.
type DeleteRequest struct {
	// Keys selects the masters to delete.
	Keys []master.Key `json:"keys" msgpack:"keys"`
}

// Delete removes the given masters with their slaves and statuses.
func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
) (struct{}, error) {
	return struct{}{}, s.cfg.Master.NewWriter(tx).Delete(ctx, req.Keys...)
}
