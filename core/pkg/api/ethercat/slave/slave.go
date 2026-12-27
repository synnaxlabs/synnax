// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package slave serves the EtherCAT slave routes.
package slave

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the EtherCAT slave API service.
type ServiceConfig struct {
	// Slave stores and retrieves slaves.
	//
	// [REQUIRED]
	Slave *slave.Service
	// Status retrieves slave statuses.
	//
	// [REQUIRED]
	Status *status.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Slave = override.Nil(c.Slave, other.Slave)
	c.Status = override.Nil(c.Status, other.Status)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("slave", c.Slave)
	v.NotNil("status", c.Status)
	return v.Error()
}

// Service serves the EtherCAT slave routes.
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
	// CreateRequest carries the slaves to create.
	CreateRequest struct {
		// Slaves are the slaves to store. A nil key mints a new one.
		Slaves []slave.Slave `json:"slaves" msgpack:"slaves"`
		// DispatchKey is stamped onto the create broadcasts so the sender skips its
		// echo.
		DispatchKey string `json:"dispatch_key" msgpack:"dispatch_key"`
		// RenameIfTaken gives a slave whose name is taken the first free number, such
		// as "PLC (1)". Without it, a taken name fails the create.
		RenameIfTaken bool `json:"rename_if_taken" msgpack:"rename_if_taken"`
	}
	// CreateResponse carries the created slaves with their keys.
	CreateResponse struct {
		// Slaves are the stored slaves, without their statuses.
		Slaves []slave.Slave `json:"slaves" msgpack:"slaves"`
	}
)

var _ bind.Returns = CreateResponse{}

// Returned implements bind.Returns.
func (r CreateResponse) Returned() []resource.ID {
	return lo.Map(r.Slaves, func(e slave.Slave, _ int) resource.ID {
		return slave.ResourceID(e.Key)
	})
}

// Replay reads back the EtherCAT slaves of a create that carried an idempotency key.
func (s *Service) Replay() bind.Replay[CreateResponse, slave.Key] {
	return bind.Replay[CreateResponse, slave.Key]{
		Index: s.cfg.Slave.Idempotency(),
		Keys: func(res CreateResponse) []slave.Key {
			return lo.Map(
				res.Slaves,
				func(e slave.Slave, _ int) slave.Key { return e.Key },
			)
		},
		Retrieve: func(
			ctx context.Context,
			tx gorp.Tx,
			rec gorp.IdempotencyRecord[slave.Key],
		) (CreateResponse, error) {
			var res CreateResponse
			if err := s.cfg.Slave.NewRetrieve().
				Where(slave.MatchKeys(rec.Keys...)).
				Entries(&res.Slaves).
				Exec(ctx, tx); err != nil {
				return CreateResponse{}, err
			}
			for i := range res.Slaves {
				res.Slaves[i].Status = nil
			}
			return res, nil
		},
	}
}

// Create stores the given slaves.
func (s *Service) Create(
	ctx context.Context,
	tx gorp.Tx,
	req CreateRequest,
) (CreateResponse, error) {
	w := s.cfg.Slave.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		WithRenameIfTaken(req.RenameIfTaken)
	for i := range req.Slaves {
		req.Slaves[i].Status = nil
		if err := w.Create(ctx, &req.Slaves[i]); err != nil {
			return CreateResponse{}, err
		}
	}
	return CreateResponse{Slaves: req.Slaves}, nil
}

var _ bind.Named = RetrieveRequest{}

// Named implements bind.Named. It returns the slaves that the top level of Where
// selects by key.
func (r RetrieveRequest) Named() []resource.ID {
	if r.Where == nil {
		return nil
	}
	return bind.Keys(r.Where.Key, slave.ResourceID)
}

// Retrieve returns the slaves that req selects and that the subject can retrieve.
func (s *Service) Retrieve(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	res := RetrieveResponse{Seq: snap.Seq()}
	q, err := ApplyRetrieve(req, s.cfg.Slave.NewRetrieve().Entries(&res.Slaves))
	if err != nil {
		return RetrieveResponse{}, err
	}
	if err := q.Where(bind.Filter(snap, slave.Match)).Exec(ctx, snap); err != nil {
		return RetrieveResponse{}, err
	}
	if !req.IncludeStatus {
		return res, nil
	}
	ids := lo.Map(res.Slaves, func(sl slave.Slave, _ int) resource.ID {
		return sl.ResourceID()
	})
	statuses, err := s.cfg.Status.Join[slave.StatusDetails](ctx, snap, ids)
	if err != nil {
		return RetrieveResponse{}, err
	}
	for i, st := range statuses {
		res.Slaves[i].Status = st
	}
	return res, nil
}

// DispatchRequest carries an action sequence to apply to one slave.
type DispatchRequest = actions.DispatchRequest[slave.Key, slave.Action]

// DispatchResponse is the response to a dispatch. Its actions are always empty: the
// Core broadcasts each action that it adds, such as the project of a new master, and
// does not return it.
type DispatchResponse = actions.DispatchResponse[slave.Action]

// Dispatch applies the action sequence to the slave atomically. Subscribers to
// sy_ethercat_slave_action_set receive the sequence after the transaction commits.
func (s *Service) Dispatch(
	ctx context.Context,
	tx gorp.Tx,
	req DispatchRequest,
) (DispatchResponse, error) {
	return actions.NoneAdded[slave.Action](
		s.cfg.Slave.NewWriter(tx).
			WithDispatchKey(req.DispatchKey).
			Apply(ctx, req.Key, req.Actions...),
	)
}

// DeleteRequest carries the keys of the slaves to delete.
type DeleteRequest struct {
	// Keys selects the slaves to delete.
	Keys []slave.Key `json:"keys" msgpack:"keys"`
}

// Delete removes the given slaves with their statuses. Each master keeps the keys in
// its bus order until the next scan rewrites it.
func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
) (struct{}, error) {
	return struct{}{}, s.cfg.Slave.NewWriter(tx).Delete(ctx, req.Keys...)
}
