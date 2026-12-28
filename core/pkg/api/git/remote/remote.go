// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package remote serves the Git remote routes.
package remote

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the Git remote API service.
type ServiceConfig struct {
	// Remote stores and retrieves the remote.
	//
	// [REQUIRED]
	Remote *remote.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Remote = override.Nil(c.Remote, other.Remote)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("remote", c.Remote)
	return v.Error()
}

// Service serves the Git remote routes.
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
	// CreateRequest carries the remote to create.
	CreateRequest struct {
		// Remotes holds one remote, since a Core follows one repository. A nil key
		// mints a new one.
		Remotes []remote.Remote `json:"remotes" msgpack:"remotes"`
	}
	// CreateResponse carries the created remote with its key.
	CreateResponse struct {
		// Remotes holds the stored remote.
		Remotes []remote.Remote `json:"remotes" msgpack:"remotes"`
	}
)

var _ bind.Returns = CreateResponse{}

// Returned implements bind.Returns.
func (r CreateResponse) Returned() []resource.ID {
	return lo.Map(r.Remotes, func(r remote.Remote, _ int) resource.ID {
		return r.ResourceID()
	})
}

// Replay reads back the remote of a create that carried an idempotency key.
func (s *Service) Replay() bind.Replay[CreateResponse, remote.Key] {
	return bind.Replay[CreateResponse, remote.Key]{
		Index: s.cfg.Remote.Idempotency(),
		Keys: func(res CreateResponse) []remote.Key {
			return lo.Map(res.Remotes, func(r remote.Remote, _ int) remote.Key {
				return r.Key
			})
		},
		Retrieve: func(
			ctx context.Context,
			tx gorp.Tx,
			rec gorp.IdempotencyRecord[remote.Key],
		) (CreateResponse, error) {
			var res CreateResponse
			if err := s.cfg.Remote.NewRetrieve().
				Where(remote.MatchKeys(rec.Keys...)).
				Entries(&res.Remotes).
				Exec(ctx, tx); err != nil {
				return CreateResponse{}, err
			}
			return res, nil
		},
	}
}

// Create stores the given remote. It returns a validation error when the Core has one
// already.
func (s *Service) Create(
	ctx context.Context,
	tx gorp.Tx,
	req CreateRequest,
) (CreateResponse, error) {
	w := s.cfg.Remote.NewWriter(tx)
	for i := range req.Remotes {
		if err := w.Create(ctx, &req.Remotes[i]); err != nil {
			return CreateResponse{}, err
		}
	}
	return CreateResponse(req), nil
}

// DispatchRequest carries an action sequence to apply to the remote.
type DispatchRequest = actions.DispatchRequest[remote.Key, remote.Action]

// Dispatch applies the action sequence to the remote atomically. Subscribers to
// sy_git_remote_action_set receive the sequence after the transaction commits.
func (s *Service) Dispatch(
	ctx context.Context,
	tx gorp.Tx,
	req DispatchRequest,
) (struct{}, error) {
	return struct{}{}, s.cfg.Remote.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		Apply(ctx, req.Key, req.Actions...)
}

// DeleteRequest carries the key of the remote to delete.
type DeleteRequest struct {
	// Keys selects the remote to delete.
	Keys []remote.Key `json:"keys" msgpack:"keys"`
}

// Delete removes the given remote with its status.
func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
) (struct{}, error) {
	return struct{}{}, s.cfg.Remote.NewWriter(tx).Delete(ctx, req.Keys...)
}

var _ bind.Named = RetrieveRequest{}

// Named implements bind.Named. It returns the remotes that the top level of Where
// selects by key.
func (r RetrieveRequest) Named() []resource.ID {
	if r.Where == nil {
		return nil
	}
	return bind.Keys(r.Where.Key, remote.ResourceID)
}

// Retrieve returns the remotes that req selects and that the subject can retrieve.
func (s *Service) Retrieve(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	res := RetrieveResponse{Seq: snap.Seq()}
	q, err := ApplyRetrieve(req, s.cfg.Remote.NewRetrieve().Entries(&res.Remotes))
	if err != nil {
		return RetrieveResponse{}, err
	}
	if err := q.Where(bind.Filter(snap, remote.Match)).Exec(ctx, snap); err != nil {
		return RetrieveResponse{}, err
	}
	return res, nil
}
