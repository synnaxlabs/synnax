// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package policy exposes to clients the policies that say which channels of the linked
// Cores this Core keeps a copy of.
package policy

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/policy"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the replication policy API service.
type ServiceConfig struct {
	// Policy stores the policies.
	//
	// [REQUIRED]
	Policy *policy.Service
	// RBAC checks what a subject can do with what a policy copies.
	//
	// [REQUIRED]
	RBAC *rbac.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.Policy = override.Nil(c.Policy, other.Policy)
	c.RBAC = override.Nil(c.RBAC, other.RBAC)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("policy", c.Policy)
	v.NotNil("rbac", c.RBAC)
	return v.Error()
}

// Service serves the replication policies.
type Service struct{ cfg ServiceConfig }

// NewService returns a Service with the given configuration.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{cfg: cfg}, nil
}

// enforce returns an error that wraps access.ErrDenied when the subject of ctx cannot
// do action to every replication policy and rule, or cannot retrieve every link and
// every sample. A policy makes the linked Cores change their rules with the user of the
// link, so this Core checks the person. It does not know the records of those Cores, so
// only a right on a whole type counts.
func (s *Service) enforce(
	ctx context.Context,
	snap gorp.Snapshot,
	action access.Action,
) error {
	e, subject := s.cfg.RBAC.NewEnforcer(snap), auth.GetSubject(ctx)
	if err := e.Enforce(ctx, access.Request{
		Subject: subject,
		Action:  action,
		Objects: []resource.ID{
			{
				Type: resource.TypeReplicationPolicy,
			},
			{Type: resource.TypeReplicationRule},
		},
	}); err != nil {
		return err
	}
	return e.Enforce(ctx, access.Request{
		Subject: subject,
		Action:  access.ActionRetrieve,
		Objects: []resource.ID{
			{Type: resource.TypeCoreLink}, {Type: resource.TypeFramer},
		},
	})
}

// CreateRequest is a request to create replication policies.
type CreateRequest struct {
	// Policies are the policies to create.
	Policies []policy.Policy `json:"policies"`
	// DispatchKey is stamped onto the create broadcasts so the sender skips its echo.
	DispatchKey string `json:"dispatch_key"`
}

// CreateResponse is a response to a CreateRequest.
type CreateResponse struct {
	// Policies are the policies that were created.
	Policies []policy.Policy `json:"policies"`
}

var _ bind.Returns = CreateResponse{}

// Returned implements bind.Returns.
func (r CreateResponse) Returned() []resource.ID {
	return lo.Map(r.Policies, func(p policy.Policy, _ int) resource.ID {
		return policy.ResourceID(p.Key)
	})
}

// Replay reads back the policies of a create that carried an idempotency key.
func (s *Service) Replay() bind.Replay[CreateResponse, policy.Key] {
	return bind.Replay[CreateResponse, policy.Key]{
		Index: s.cfg.Policy.Idempotency(),
		Keys: func(res CreateResponse) []policy.Key {
			return lo.Map(
				res.Policies,
				func(p policy.Policy, _ int) policy.Key { return p.Key },
			)
		},
		Retrieve: func(
			ctx context.Context,
			tx gorp.Tx,
			rec gorp.IdempotencyRecord[policy.Key],
		) (CreateResponse, error) {
			var res CreateResponse
			if err := s.cfg.Policy.NewRetrieve().
				Where(policy.MatchKeys(rec.Keys...)).
				Entries(&res.Policies).
				Exec(ctx, tx); err != nil {
				return CreateResponse{}, err
			}
			return res, nil
		},
	}
}

// Create creates the policies. The subject needs create on all replication policies and
// rules, and retrieve on all links and samples. Create returns the validation errors of
// policy.Writer.CreateMany.
func (s *Service) Create(
	ctx context.Context,
	tx gorp.Tx,
	req CreateRequest,
) (CreateResponse, error) {
	if err := s.enforce(ctx, tx, access.ActionCreate); err != nil {
		return CreateResponse{}, err
	}
	if err := s.cfg.Policy.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		CreateMany(ctx, &req.Policies); err != nil {
		return CreateResponse{}, err
	}
	return CreateResponse{Policies: req.Policies}, nil
}

// DispatchRequest carries an action sequence to apply to a single policy.
type DispatchRequest = actions.DispatchRequest[policy.Key, policy.Action]

// Dispatch applies the action sequence to the target policy atomically. The subject
// needs the rights of Create, with update in place of create. Subscribers to the action
// signals of policies receive the sequence after the transaction commits.
func (s *Service) Dispatch(
	ctx context.Context,
	tx gorp.Tx,
	req DispatchRequest,
) (struct{}, error) {
	if err := s.enforce(ctx, tx, access.ActionUpdate); err != nil {
		return struct{}{}, err
	}
	return struct{}{}, s.cfg.Policy.NewWriter(tx).
		WithDispatchKey(req.DispatchKey).
		Apply(ctx, req.Key, req.Actions...)
}

// DeleteRequest is a request to delete replication policies.
type DeleteRequest struct {
	// Keys are the keys of the policies to delete.
	Keys []policy.Key `json:"keys"`
}

// Delete deletes the policies with the given keys. A key that matches no policy is
// ignored. The subject needs the rights of Create, with delete in place of create.
func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
) (struct{}, error) {
	if err := s.enforce(ctx, tx, access.ActionDelete); err != nil {
		return struct{}{}, err
	}
	return struct{}{}, s.cfg.Policy.NewWriter(tx).Delete(ctx, req.Keys...)
}

var _ bind.Named = RetrieveRequest{}

// Named implements bind.Named. It returns the policies that the top level of Where
// selects by key.
func (r RetrieveRequest) Named() []resource.ID {
	if r.Where == nil {
		return nil
	}
	return bind.Keys(r.Where.Key, policy.ResourceID)
}

// Retrieve returns the policies that req selects and that the subject can retrieve.
func (s *Service) Retrieve(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	res := RetrieveResponse{Seq: snap.Seq()}
	q, err := ApplyRetrieve(req, s.cfg.Policy.NewRetrieve().Entries(&res.Policies))
	if err != nil {
		return RetrieveResponse{}, err
	}
	if err = q.Where(bind.Filter(snap, policy.Match)).Exec(ctx, snap); err != nil {
		return RetrieveResponse{}, err
	}
	return res, nil
}
