// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package port serves the serial port routes.
package port

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/serial/port"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the serial port API service.
type ServiceConfig struct {
	// Port stores and retrieves ports.
	//
	// [REQUIRED]
	Port *port.Service
	// Status retrieves port statuses.
	//
	// [REQUIRED]
	Status *status.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Port = override.Nil(c.Port, other.Port)
	c.Status = override.Nil(c.Status, other.Status)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("port", c.Port)
	v.NotNil("status", c.Status)
	return v.Error()
}

// Service serves the serial port routes.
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
	// CreateRequest carries the ports to create.
	CreateRequest struct {
		// Ports are the ports to store. A nil key mints a new one.
		Ports []port.Port `json:"ports" msgpack:"ports"`
		// DispatchKey is stamped onto the create broadcasts so the sender skips its
		// echo.
		DispatchKey string `json:"dispatch_key" msgpack:"dispatch_key"`
		// RenameIfTaken gives a port whose name is taken the first free number, such as
		// "PLC (1)". Without it, a taken name fails the create.
		RenameIfTaken bool `json:"rename_if_taken" msgpack:"rename_if_taken"`
	}
	// CreateResponse carries the created ports with their keys.
	CreateResponse struct {
		// Ports are the stored ports, without their statuses.
		Ports []port.Port `json:"ports" msgpack:"ports"`
	}
)

var _ bind.Returns = CreateResponse{}

// Returned implements bind.Returns.
func (r CreateResponse) Returned() []resource.ID {
	return lo.Map(r.Ports, func(e port.Port, _ int) resource.ID {
		return port.ResourceID(e.Key)
	})
}

// Replay reads back the serial ports of a create that carried an idempotency key.
func (s *Service) Replay() bind.Replay[CreateResponse, port.Key] {
	return bind.Replay[CreateResponse, port.Key]{
		Index: s.cfg.Port.Idempotency(),
		Keys: func(res CreateResponse) []port.Key {
			return lo.Map(res.Ports, func(e port.Port, _ int) port.Key { return e.Key })
		},
		Retrieve: func(
			ctx context.Context,
			tx gorp.Tx,
			rec gorp.IdempotencyRecord[port.Key],
		) (CreateResponse, error) {
			var res CreateResponse
			if err := s.cfg.Port.NewRetrieve().
				Where(port.MatchKeys(rec.Keys...)).
				Entries(&res.Ports).
				Exec(ctx, tx); err != nil {
				return CreateResponse{}, err
			}
			for i := range res.Ports {
				res.Ports[i].Status = nil
			}
			return res, nil
		},
	}
}

// Create stores the given ports.
func (s *Service) Create(
	ctx context.Context,
	tx gorp.Tx,
	req CreateRequest,
) (CreateResponse, error) {
	w := s.cfg.Port.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		WithRenameIfTaken(req.RenameIfTaken)
	for i := range req.Ports {
		req.Ports[i] = withoutStatus(req.Ports[i])
		if err := w.Create(ctx, &req.Ports[i]); err != nil {
			return CreateResponse{}, err
		}
	}
	return CreateResponse{Ports: req.Ports}, nil
}

var _ bind.Named = RetrieveRequest{}

// Named implements bind.Named. It returns the ports that the top level of Where
// selects by key.
func (r RetrieveRequest) Named() []resource.ID {
	if r.Where == nil {
		return nil
	}
	return bind.Keys(r.Where.Key, port.ResourceID)
}

// Retrieve returns the ports that req selects and that the subject can retrieve.
func (s *Service) Retrieve(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	res := RetrieveResponse{Seq: snap.Seq()}
	q, err := ApplyRetrieve(req, s.cfg.Port.NewRetrieve().Entries(&res.Ports))
	if err != nil {
		return RetrieveResponse{}, err
	}
	if err := q.Where(bind.Filter(snap, port.Match)).Exec(ctx, snap); err != nil {
		return RetrieveResponse{}, err
	}
	if !req.IncludeStatus {
		return res, nil
	}
	ids := lo.Map(res.Ports, func(p port.Port, _ int) resource.ID {
		return p.ResourceID()
	})
	statuses, err := s.cfg.Status.Join[port.StatusDetails](ctx, snap, ids)
	if err != nil {
		return RetrieveResponse{}, err
	}
	for i, st := range statuses {
		res.Ports[i].Status = st
	}
	return res, nil
}

// withoutStatus drops a status the client sent, because the Core owns each status.
func withoutStatus(p port.Port) port.Port {
	p.Status = nil
	return p
}

// DispatchRequest carries an action sequence to apply to one port.
type DispatchRequest = actions.DispatchRequest[port.Key, port.Action]

// Dispatch applies the action sequence to the port atomically. Subscribers to the
// port action signals receive the sequence after the transaction commits.
func (s *Service) Dispatch(
	ctx context.Context,
	tx gorp.Tx,
	req DispatchRequest,
) (struct{}, error) {
	return struct{}{}, s.cfg.Port.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		Apply(ctx, req.Key, req.Actions...)
}

// DeleteRequest carries the keys of the ports to delete.
type DeleteRequest struct {
	// Keys selects the ports to delete.
	Keys []port.Key `json:"keys" msgpack:"keys"`
}

// Delete removes the given ports with their statuses.
func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
) (struct{}, error) {
	return struct{}{}, s.cfg.Port.NewWriter(tx).Delete(ctx, req.Keys...)
}
