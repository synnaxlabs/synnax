// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package socket serves the UDP socket routes.
package socket

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/udp/socket"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the UDP socket API service.
type ServiceConfig struct {
	// Socket stores and retrieves sockets.
	//
	// [REQUIRED]
	Socket *socket.Service
	// Status retrieves socket statuses.
	//
	// [REQUIRED]
	Status *status.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Socket = override.Nil(c.Socket, other.Socket)
	c.Status = override.Nil(c.Status, other.Status)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("socket", c.Socket)
	v.NotNil("status", c.Status)
	return v.Error()
}

// Service serves the UDP socket routes.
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
	// CreateRequest carries the sockets to create.
	CreateRequest struct {
		// Sockets are the sockets to store. A nil key mints a new one.
		Sockets []socket.Socket `json:"sockets" msgpack:"sockets"`
		// DispatchKey is stamped onto the create broadcasts so the sender skips its
		// echo.
		DispatchKey string `json:"dispatch_key" msgpack:"dispatch_key"`
		// RenameIfTaken gives a socket whose name is taken the first free number, such
		// as "PLC (1)". Without it, a taken name fails the create.
		RenameIfTaken bool `json:"rename_if_taken" msgpack:"rename_if_taken"`
	}
	// CreateResponse carries the created sockets with their keys.
	CreateResponse struct {
		// Sockets are the stored sockets, without their statuses.
		Sockets []socket.Socket `json:"sockets" msgpack:"sockets"`
	}
)

var _ bind.Returns = CreateResponse{}

// Returned implements bind.Returns.
func (r CreateResponse) Returned() []resource.ID {
	return lo.Map(r.Sockets, func(e socket.Socket, _ int) resource.ID {
		return socket.ResourceID(e.Key)
	})
}

// Replay reads back the UDP sockets of a create that carried an idempotency key.
func (s *Service) Replay() bind.Replay[CreateResponse, socket.Key] {
	return bind.Replay[CreateResponse, socket.Key]{
		Index: s.cfg.Socket.Idempotency(),
		Keys: func(res CreateResponse) []socket.Key {
			return lo.Map(
				res.Sockets,
				func(e socket.Socket, _ int) socket.Key { return e.Key },
			)
		},
		Retrieve: func(
			ctx context.Context,
			tx gorp.Tx,
			rec gorp.IdempotencyRecord[socket.Key],
		) (CreateResponse, error) {
			var res CreateResponse
			if err := s.cfg.Socket.NewRetrieve().
				Where(socket.MatchKeys(rec.Keys...)).
				Entries(&res.Sockets).
				Exec(ctx, tx); err != nil {
				return CreateResponse{}, err
			}
			for i := range res.Sockets {
				res.Sockets[i].Status = nil
			}
			return res, nil
		},
	}
}

// Create stores the given sockets.
func (s *Service) Create(
	ctx context.Context,
	tx gorp.Tx,
	req CreateRequest,
) (CreateResponse, error) {
	w := s.cfg.Socket.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		WithRenameIfTaken(req.RenameIfTaken)
	for i := range req.Sockets {
		req.Sockets[i] = withoutStatus(req.Sockets[i])
		if err := w.Create(ctx, &req.Sockets[i]); err != nil {
			return CreateResponse{}, err
		}
	}
	return CreateResponse{Sockets: req.Sockets}, nil
}

var _ bind.Named = RetrieveRequest{}

// Named implements bind.Named. It returns the sockets that the top level of Where
// selects by key.
func (r RetrieveRequest) Named() []resource.ID {
	if r.Where == nil {
		return nil
	}
	return bind.Keys(r.Where.Key, socket.ResourceID)
}

// Retrieve returns the sockets that req selects and that the subject can retrieve.
func (s *Service) Retrieve(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	res := RetrieveResponse{Seq: snap.Seq()}
	q, err := ApplyRetrieve(req, s.cfg.Socket.NewRetrieve().Entries(&res.Sockets))
	if err != nil {
		return RetrieveResponse{}, err
	}
	if err := q.Where(bind.Filter(snap, socket.Match)).Exec(ctx, snap); err != nil {
		return RetrieveResponse{}, err
	}
	if !req.IncludeStatus {
		return res, nil
	}
	ids := lo.Map(res.Sockets, func(sk socket.Socket, _ int) resource.ID {
		return sk.ResourceID()
	})
	statuses, err := s.cfg.Status.Join[socket.StatusDetails](ctx, snap, ids)
	if err != nil {
		return RetrieveResponse{}, err
	}
	for i, st := range statuses {
		res.Sockets[i].Status = st
	}
	return res, nil
}

// withoutStatus drops a status the client sent, because the Core owns each status.
func withoutStatus(sk socket.Socket) socket.Socket {
	sk.Status = nil
	return sk
}

// DispatchRequest carries an action sequence to apply to one socket.
type DispatchRequest = actions.DispatchRequest[socket.Key, socket.Action]

// Dispatch applies the action sequence to the socket atomically. Subscribers to the
// socket action signals receive the sequence after the transaction commits.
func (s *Service) Dispatch(
	ctx context.Context,
	tx gorp.Tx,
	req DispatchRequest,
) (struct{}, error) {
	return struct{}{}, s.cfg.Socket.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		Apply(ctx, req.Key, req.Actions...)
}

// DeleteRequest carries the keys of the sockets to delete.
type DeleteRequest struct {
	// Keys selects the sockets to delete.
	Keys []socket.Key `json:"keys" msgpack:"keys"`
}

// Delete removes the given sockets with their statuses.
func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
) (struct{}, error) {
	return struct{}{}, s.cfg.Socket.NewWriter(tx).Delete(ctx, req.Keys...)
}
