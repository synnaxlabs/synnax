// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package scale exposes scales to clients of the Core API. A scale turns the reading of
// a sensor into a value in its engineering unit.
package scale

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the scale API service.
type ServiceConfig struct {
	// Scale stores and retrieves scales.
	//
	// [REQUIRED]
	Scale *scale.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Scale = override.Nil(c.Scale, other.Scale)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("scale", c.Scale)
	return v.Error()
}

// Service is the API for scales.
type Service struct{ internal *scale.Service }

// NewService opens a Service with the given configuration.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{internal: cfg.Scale}, nil
}

// CreateRequest holds the scales to create.
type CreateRequest struct {
	// Scales are the scales to create.
	Scales []scale.Scale `json:"scales"`
	// DispatchKey is stamped onto the create broadcasts so the sender skips its echo.
	DispatchKey string `json:"dispatch_key"`
	// RenameIfTaken gives a scale whose name is taken the first free number, such as
	// "PT-104 (1)". Without it, a taken name fails the create.
	RenameIfTaken bool `json:"rename_if_taken"`
}

// CreateResponse holds the created scales.
type CreateResponse struct {
	// Scales are the created scales, each with its key.
	Scales []scale.Scale `json:"scales"`
}

var _ bind.Returns = CreateResponse{}

// Returned implements bind.Returns.
func (r CreateResponse) Returned() []resource.ID {
	return lo.Map(r.Scales, func(s scale.Scale, _ int) resource.ID {
		return scale.ResourceID(s.Key)
	})
}

// Replay reads back the scales of a create that carried an idempotency key.
func (s *Service) Replay() bind.Replay[CreateResponse, scale.Key] {
	return bind.Replay[CreateResponse, scale.Key]{
		Index: s.internal.Idempotency(),
		Keys: func(res CreateResponse) []scale.Key {
			return lo.Map(
				res.Scales,
				func(s scale.Scale, _ int) scale.Key { return s.Key },
			)
		},
		Retrieve: func(
			ctx context.Context,
			tx gorp.Tx,
			rec gorp.IdempotencyRecord[scale.Key],
		) (CreateResponse, error) {
			var res CreateResponse
			if err := s.internal.NewRetrieve().
				Where(scale.MatchKeys(rec.Keys...)).
				Entries(&res.Scales).
				Exec(ctx, tx); err != nil {
				return CreateResponse{}, err
			}
			return res, nil
		},
	}
}

// Create creates the scales. It returns a validation error when a scale is not valid, a
// scale with its key exists, or another one has its name in its project.
func (s *Service) Create(
	ctx context.Context,
	tx gorp.Tx,
	req CreateRequest,
) (CreateResponse, error) {
	if err := s.internal.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		WithRenameIfTaken(req.RenameIfTaken).
		CreateMany(ctx, req.Scales); err != nil {
		return CreateResponse{}, err
	}
	return CreateResponse{Scales: req.Scales}, nil
}

var _ bind.Named = RetrieveRequest{}

// Named implements bind.Named. It returns the scales that the top level of Where selects
// by key.
func (r RetrieveRequest) Named() []resource.ID {
	if r.Where == nil {
		return nil
	}
	return bind.Keys(r.Where.Key, scale.ResourceID)
}

// Retrieve returns the scales that req selects and that the subject can retrieve, with
// their uses when the request asks for them.
func (s *Service) Retrieve(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	res := RetrieveResponse{Seq: snap.Seq()}
	q, err := ApplyRetrieve(req, s.internal.NewRetrieve().Entries(&res.Scales))
	if err != nil {
		return RetrieveResponse{}, err
	}
	if err = q.Where(bind.Filter(snap, scale.Match)).Exec(ctx, snap); err != nil {
		return RetrieveResponse{}, err
	}
	if req.IncludeUses {
		if err = s.fillUses(ctx, snap, res.Scales); err != nil {
			return RetrieveResponse{}, err
		}
	}
	return res, nil
}

// fillUses sets the uses of each scale, leaving out the records that the subject cannot
// retrieve. A scale with no readable uses gets empty uses, so the response tells it
// apart from a scale whose uses were not asked for.
func (s *Service) fillUses(
	ctx context.Context,
	snap bind.Snapshot,
	scales []scale.Scale,
) error {
	for i := range scales {
		uses, err := s.internal.Uses(ctx, snap, scales[i].Key)
		if err != nil {
			return err
		}
		scales[i].Uses = lo.Filter(
			uses,
			func(id resource.ID, _ int) bool { return snap.Allowed(id) },
		)
	}
	return nil
}

// DispatchRequest carries an action sequence to apply to one scale.
type DispatchRequest = actions.DispatchRequest[scale.Key, scale.Action]

// DispatchResponse is the response to a dispatch. Its actions are always empty, as the
// Core adds none.
type DispatchResponse = actions.DispatchResponse[scale.Action]

// Dispatch applies the actions to the scale atomically. Subscribers to the scale action
// signals receive them after the transaction commits.
func (s *Service) Dispatch(
	ctx context.Context,
	tx gorp.Tx,
	req DispatchRequest,
) (DispatchResponse, error) {
	return actions.NoneAdded[scale.Action](
		s.internal.NewWriter(tx).
			WithDispatchKey(req.DispatchKey).
			Apply(ctx, req.Key, req.Actions...),
	)
}

// DeleteRequest selects the scales to delete.
type DeleteRequest struct {
	// Keys are the keys of the scales to delete.
	Keys []scale.Key `json:"keys"`
}

// Delete deletes the scales. A key that matches no scale is ignored. It returns a
// validation error for a scale that a record uses, and then deletes none of them.
func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
) (struct{}, error) {
	return struct{}{}, s.internal.NewWriter(tx).Delete(ctx, req.Keys...)
}
