// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package cleanup exposes cleanup rules to clients of the Core API.
package cleanup

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/cleanup"
	"github.com/synnaxlabs/synnax/pkg/service/cleanup/runtime"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the cleanup API service.
type ServiceConfig struct {
	// Cleanup stores and retrieves cleanup rules.
	//
	// [REQUIRED]
	Cleanup *cleanup.Service
	// Runtime works out what a rule deletes.
	//
	// [REQUIRED]
	Runtime *runtime.Service
	// DB holds the policies that a preview checks.
	//
	// [REQUIRED]
	DB *gorp.DB
	// RBAC checks that a subject can delete the samples that a rule deletes.
	//
	// [REQUIRED]
	RBAC *rbac.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Cleanup = override.Nil(c.Cleanup, other.Cleanup)
	c.Runtime = override.Nil(c.Runtime, other.Runtime)
	c.DB = override.Nil(c.DB, other.DB)
	c.RBAC = override.Nil(c.RBAC, other.RBAC)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("cleanup", c.Cleanup)
	v.NotNil("runtime", c.Runtime)
	v.NotNil("db", c.DB)
	v.NotNil("rbac", c.RBAC)
	return v.Error()
}

// Service creates, changes, retrieves, and deletes cleanup rules for clients.
type Service struct {
	internal *cleanup.Service
	runtime  *runtime.Service
	db       *gorp.DB
	access   *rbac.Service
}

// NewService returns a Service with the given configuration.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{
		internal: cfg.Cleanup,
		runtime:  cfg.Runtime,
		db:       cfg.DB,
		access:   cfg.RBAC,
	}, nil
}

// CreateRequest is a request to create cleanup rules.
type CreateRequest struct {
	// Rules are the rules to create. The Core sets when each one starts.
	Rules []cleanup.Rule `json:"rules"`
	// DispatchKey is stamped onto the create broadcasts so the sender skips its echo.
	DispatchKey string `json:"dispatch_key"`
}

// CreateResponse is a response to a CreateRequest.
type CreateResponse struct {
	// Rules are the rules that were created.
	Rules []cleanup.Rule `json:"rules"`
}

var _ bind.Returns = CreateResponse{}

// Returned implements bind.Returns.
func (r CreateResponse) Returned() []resource.ID {
	return lo.Map(r.Rules, func(e cleanup.Rule, _ int) resource.ID {
		return cleanup.ResourceID(e.Key)
	})
}

// Replay reads back the rules of a create that carried an idempotency key.
func (s *Service) Replay() bind.Replay[CreateResponse, cleanup.Key] {
	return bind.Replay[CreateResponse, cleanup.Key]{
		Index: s.internal.Idempotency(),
		Keys: func(res CreateResponse) []cleanup.Key {
			return lo.Map(
				res.Rules,
				func(r cleanup.Rule, _ int) cleanup.Key { return r.Key },
			)
		},
		Retrieve: func(
			ctx context.Context,
			tx gorp.Tx,
			rec gorp.IdempotencyRecord[cleanup.Key],
		) (CreateResponse, error) {
			var res CreateResponse
			if err := s.internal.NewRetrieve().
				Where(cleanup.MatchKeys(rec.Keys...)).
				Entries(&res.Rules).
				Exec(ctx, tx); err != nil {
				return CreateResponse{}, err
			}
			return res, nil
		},
	}
}

// Create creates the rules. The subject must be able to delete the samples that each
// rule deletes, or Create returns an error that wraps access.ErrDenied. It returns a
// validation error when a target already has a rule.
func (s *Service) Create(
	ctx context.Context,
	tx gorp.Tx,
	req CreateRequest,
) (CreateResponse, error) {
	if err := s.enforceDelete(ctx, tx, req.Rules...); err != nil {
		return CreateResponse{}, err
	}
	if err := s.internal.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		CreateMany(ctx, &req.Rules); err != nil {
		return CreateResponse{}, err
	}
	return CreateResponse{Rules: req.Rules}, nil
}

// DispatchRequest carries an action sequence to apply to a single cleanup rule.
type DispatchRequest = actions.DispatchRequest[cleanup.Key, cleanup.Action]

// DispatchResponse is the response to a dispatch. It holds the new start of a rule that
// the actions shorten.
type DispatchResponse = actions.DispatchResponse[cleanup.Action]

// Dispatch applies the action sequence to the target rule atomically. The subject needs
// the same access to samples as for Create. Subscribers to the cleanup rule action
// signals receive the sequence after the transaction commits.
func (s *Service) Dispatch(
	ctx context.Context,
	tx gorp.Tx,
	req DispatchRequest,
) (DispatchResponse, error) {
	var r cleanup.Rule
	if err := s.internal.NewRetrieve().
		Where(cleanup.MatchKeys(req.Key)).
		Entry(&r).
		Exec(ctx, tx); err != nil {
		return DispatchResponse{}, err
	}
	if err := s.enforceDelete(ctx, tx, r); err != nil {
		return DispatchResponse{}, err
	}
	return actions.Added(
		s.internal.NewWriter(tx).
			WithDispatchKey(req.DispatchKey).
			Apply(ctx, req.Key, req.Actions...),
	)
}

// enforceDelete returns an error that wraps access.ErrDenied when the subject of ctx
// cannot delete the samples that one of rules deletes: those of a channel, or those of
// every channel for a wider target, since any channel can join it later.
func (s *Service) enforceDelete(
	ctx context.Context,
	snap gorp.Snapshot,
	rules ...cleanup.Rule,
) error {
	return s.access.NewEnforcer(snap).Enforce(ctx, access.Request{
		Subject: auth.GetSubject(ctx),
		Action:  access.ActionDelete,
		Objects: lo.Map(rules, func(r cleanup.Rule, _ int) resource.ID {
			id := resource.ID{Type: resource.TypeFramer}
			if r.Target != nil && r.Target.Type == resource.TypeChannel {
				id.Key = r.Target.Key
			}
			return id
		}),
	})
}

// PreviewRequest is a request to preview a cleanup rule.
type PreviewRequest struct {
	// Rule is the rule to preview, which need not be saved. It takes the place of the
	// rule that its target has.
	Rule cleanup.Rule `json:"rule"`
}

// Preview returns what the rule of req would delete and keep. It changes nothing. The
// subject needs the same access to samples as for Create.
func (s *Service) Preview(
	ctx context.Context,
	req PreviewRequest,
) (cleanup.Preview, error) {
	if err := s.db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		return s.enforceDelete(ctx, snap, req.Rule)
	}); err != nil {
		return cleanup.Preview{}, err
	}
	return s.runtime.Preview(ctx, req.Rule)
}

var _ bind.Named = RetrieveRequest{}

// Named implements bind.Named. It returns the rules that the top level of Where selects
// by key.
func (r RetrieveRequest) Named() []resource.ID {
	if r.Where == nil {
		return nil
	}
	return bind.Keys(r.Where.Key, cleanup.ResourceID)
}

// Retrieve returns the rules that req selects and that the subject can retrieve.
func (s *Service) Retrieve(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	res := RetrieveResponse{Seq: snap.Seq()}
	q, err := ApplyRetrieve(req, s.internal.NewRetrieve().Entries(&res.Rules))
	if err != nil {
		return RetrieveResponse{}, err
	}
	if err = q.Where(bind.Filter(snap, cleanup.Match)).Exec(ctx, snap); err != nil {
		return RetrieveResponse{}, err
	}
	return res, nil
}

// DeleteRequest is a request to delete cleanup rules.
type DeleteRequest struct {
	// Keys are the keys of the rules to delete.
	Keys []cleanup.Key `json:"keys"`
}

// Delete deletes the rules with the given keys. A key that matches no rule is ignored.
func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
) (struct{}, error) {
	return struct{}{}, s.internal.NewWriter(tx).Delete(ctx, req.Keys...)
}
