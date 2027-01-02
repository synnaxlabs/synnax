// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package panel exposes the panels of Console projects to clients of the Core API.
package panel

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// OwnedTables returns the tables of the records that a user can own, so the write
// binder lets the owner change them without other access. A draft panel is owned by
// the user it uses.
func OwnedTables() []string { return []string{string(resource.TypePanel)} }

// OwnedPlaces returns the tables that the owner of a draft panel can place it in with
// only retrieve on the target: its project.
func OwnedPlaces() []string { return []string{string(resource.TypeProject)} }

// ServiceConfig is the configuration for the panel API service.
type ServiceConfig struct {
	// Panel stores and retrieves panels.
	//
	// [REQUIRED]
	Panel *panel.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Panel = override.Nil(c.Panel, other.Panel)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("panel", c.Panel)
	return v.Error()
}

// Service is the API-layer panel service. Its write handlers run in the transaction
// of the write binder, which checks their access.
type Service struct {
	internal *panel.Service
}

func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{
		internal: cfg.Panel,
	}, nil
}

type (
	CreateRequest struct {
		// Panels are the panels to create. A shared panel with no project is global. A
		// draft needs a project.
		Panels []panel.Panel `json:"panels"`
		// DispatchKey is stamped onto the create broadcasts so the sender skips its
		// echo.
		DispatchKey string `json:"dispatch_key"`
		// RenameIfTaken gives a panel whose name is taken the first free number, such
		// as "Overview (1)". Without it, a taken name fails the create.
		RenameIfTaken bool `json:"rename_if_taken"`
	}
	CreateResponse struct {
		Panels []panel.Panel `json:"panels"`
	}
)

var _ bind.Returns = CreateResponse{}

// Returned implements bind.Returns.
func (r CreateResponse) Returned() []resource.ID {
	return lo.Map(r.Panels, func(e panel.Panel, _ int) resource.ID {
		return panel.ResourceID(e.Key)
	})
}

// Replay reads back the panels of a create that carried an idempotency key.
func (s *Service) Replay() bind.Replay[CreateResponse, panel.Key] {
	return bind.Replay[CreateResponse, panel.Key]{
		Index: s.internal.Idempotency(),
		Keys: func(res CreateResponse) []panel.Key {
			return lo.Map(
				res.Panels,
				func(e panel.Panel, _ int) panel.Key { return e.Key },
			)
		},
		Retrieve: func(
			ctx context.Context,
			tx gorp.Tx,
			rec gorp.IdempotencyRecord[panel.Key],
		) (CreateResponse, error) {
			var res CreateResponse
			if err := s.internal.NewRetrieve().
				Where(panel.MatchKeys(rec.Keys...)).
				Entries(&res.Panels).
				Exec(ctx, tx); err != nil {
				return CreateResponse{}, err
			}
			return res, nil
		},
	}
}

// Create creates the panels. It returns a validation error when a draft does not belong
// to a project, or when a panel with its key exists.
func (s *Service) Create(
	ctx context.Context,
	tx gorp.Tx,
	req CreateRequest,
) (CreateResponse, error) {
	if err := s.internal.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		WithRenameIfTaken(req.RenameIfTaken).
		CreateMany(ctx, &req.Panels); err != nil {
		return CreateResponse{}, err
	}
	return CreateResponse{Panels: req.Panels}, nil
}

var _ bind.Named = RetrieveRequest{}

// Named implements bind.Named. It returns the panels that the top level of Where
// selects by key.
func (r RetrieveRequest) Named() []resource.ID {
	if r.Where == nil {
		return nil
	}
	return bind.Keys(r.Where.Key, panel.ResourceID)
}

// Retrieve returns the panels that req selects and that the subject can retrieve.
func (s *Service) Retrieve(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	res := RetrieveResponse{Seq: snap.Seq()}
	q, err := ApplyRetrieve(req, s.internal.NewRetrieve().Entries(&res.Panels))
	if err != nil {
		return RetrieveResponse{}, err
	}
	if err = q.Where(bind.Filter(snap, panel.Match)).Exec(ctx, snap); err != nil {
		return RetrieveResponse{}, err
	}
	return res, nil
}

// DispatchRequest carries an action sequence to apply to a single panel.
type DispatchRequest = actions.DispatchRequest[panel.Key, panel.Action]

// DispatchResponse is the response to a dispatch. Its actions are always empty, as
// the Core adds none.
type DispatchResponse = actions.DispatchResponse[panel.Action]

// Dispatch applies the action sequence to the target panel in tx. Subscribers to the
// panel action signals receive the sequence after the transaction commits.
func (s *Service) Dispatch(
	ctx context.Context,
	tx gorp.Tx,
	req DispatchRequest,
) (DispatchResponse, error) {
	return actions.NoneAdded[panel.Action](
		s.internal.NewWriter(tx).
			WithDispatchKey(req.DispatchKey).
			Apply(ctx, req.Key, req.Actions...),
	)
}

type DeleteRequest struct {
	Keys []panel.Key `json:"keys"`
}

// Delete deletes the panels with the given keys. A key that matches no panel is
// ignored.
func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
) (struct{}, error) {
	return struct{}{}, s.internal.NewWriter(tx).Delete(ctx, req.Keys...)
}
