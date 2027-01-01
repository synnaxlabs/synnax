// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package group exposes the groups of the resource tree to clients of the Core API.
package group

import (
	"context"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/channel/tree"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the group API service.
type ServiceConfig struct {
	// DB holds the committed policies that a dispatch checks.
	//
	// [REQUIRED]
	DB *gorp.DB
	// RBAC checks the access of a dispatch before it prepares.
	//
	// [REQUIRED]
	RBAC *rbac.Service
	// Group stores and retrieves groups.
	//
	// [REQUIRED]
	Group *group.Service
	// Tree applies dispatched actions to channel folders.
	//
	// [REQUIRED]
	Tree *tree.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.DB = override.Nil(c.DB, other.DB)
	c.RBAC = override.Nil(c.RBAC, other.RBAC)
	c.Group = override.Nil(c.Group, other.Group)
	c.Tree = override.Nil(c.Tree, other.Tree)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("db", c.DB)
	v.NotNil("rbac", c.RBAC)
	v.NotNil("group", c.Group)
	v.NotNil("tree", c.Tree)
	return v.Error()
}

type Service struct {
	db       *gorp.DB
	access   *rbac.Service
	internal *group.Service
	tree     *tree.Service
}

func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{
		db:       cfg.DB,
		access:   cfg.RBAC,
		internal: cfg.Group,
		tree:     cfg.Tree,
	}, nil
}

type (
	// CreateRequest holds the groups to create. A group with a zero key gets a new one.
	CreateRequest struct {
		Groups []group.Group `json:"groups"`
	}
	CreateResponse struct {
		Groups []group.Group `json:"groups"`
	}
)

var _ bind.Returns = CreateResponse{}

// Returned implements bind.Returns.
func (r CreateResponse) Returned() []resource.ID {
	return lo.Map(r.Groups, func(e group.Group, _ int) resource.ID {
		return group.ResourceID(e.Key)
	})
}

// Replay reads back the groups of a create that carried an idempotency key.
func (s *Service) Replay() bind.Replay[CreateResponse, group.Key] {
	return bind.Replay[CreateResponse, group.Key]{
		Index: s.internal.Idempotency(),
		Keys: func(res CreateResponse) []group.Key {
			return lo.Map(
				res.Groups,
				func(e group.Group, _ int) group.Key { return e.Key },
			)
		},
		Retrieve: func(
			ctx context.Context,
			tx gorp.Tx,
			rec gorp.IdempotencyRecord[group.Key],
		) (CreateResponse, error) {
			var res CreateResponse
			if err := s.internal.NewRetrieve().
				Where(group.MatchKeys(rec.Keys...)).
				Entries(&res.Groups).
				Exec(ctx, tx); err != nil {
				return CreateResponse{}, err
			}
			return res, nil
		},
	}
}

// Create creates the groups, in order. It returns an error wrapping
// validate.ErrValidation when the request holds no groups or a group with one of their
// keys exists.
func (s *Service) Create(
	ctx context.Context,
	tx gorp.Tx,
	req CreateRequest,
) (CreateResponse, error) {
	if len(req.Groups) == 0 {
		return CreateResponse{}, validate.PathedError(validate.ErrRequired, "groups")
	}
	w := s.internal.NewWriter(tx)
	for i := range req.Groups {
		if err := w.Create(ctx, &req.Groups[i]); err != nil {
			return CreateResponse{}, err
		}
	}
	return CreateResponse(req), nil
}

// DispatchRequest carries an action sequence to apply to a single group.
type DispatchRequest = actions.DispatchRequest[group.Key, group.Action]

// DispatchResponse is the response to a dispatch. Its actions are always empty, as
// the Core adds none.
type DispatchResponse = actions.DispatchResponse[group.Action]

// PrepareDispatch prepares the text part of a dispatch to a channel folder, outside the
// write lock, for Dispatch. It returns nil for any other group. It returns an error
// that wraps access.ErrDenied, and reads no group, when the subject cannot update the
// group of req, whether or not it exists.
func (s *Service) PrepareDispatch(
	ctx context.Context,
	req DispatchRequest,
) (*tree.TextPass, error) {
	if err := s.db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		return s.enforceUpdate(ctx, snap, req.Key)
	}); err != nil {
		return nil, err
	}
	return s.tree.PrepareDispatchGroup(ctx, req.Key, req.Actions...)
}

// enforceUpdate returns an error that wraps access.ErrDenied when the policies in snap
// do not let the subject update the group with key.
func (s *Service) enforceUpdate(
	ctx context.Context,
	snap gorp.Snapshot,
	key group.Key,
) error {
	return s.access.NewEnforcer(snap).Enforce(ctx, access.Request{
		Subject: auth.GetSubject(ctx),
		Action:  access.ActionUpdate,
		Objects: []resource.ID{group.ResourceID(key)},
	})
}

// createdIn reports whether tx created the group with key.
func createdIn(tx gorp.Tx, key group.Key) bool {
	target := gorp.Target{Table: string(resource.TypeGroup), Key: key.String()}
	return slices.ContainsFunc(gorp.ChangesOf(tx), func(c gorp.Change) bool {
		return c.Kind == gorp.ChangeCreate && c.Record == target
	})
}

// Dispatch applies the action sequence to the target group atomically. Subscribers to
// the group action signals receive the sequence after the transaction commits. A
// channel folder takes the actions through tree.Service.DispatchGroup. Dispatch returns
// the access error of PrepareDispatch before it reads a group that tx did not create.
func (s *Service) Dispatch(
	ctx context.Context,
	tx gorp.Tx,
	req DispatchRequest,
) (DispatchResponse, error) {
	if err := s.enforceUpdate(ctx, tx, req.Key); err != nil &&
		(!errors.Is(err, access.ErrDenied) || !createdIn(tx, req.Key)) {
		return DispatchResponse{}, err
	}
	return s.DispatchPrepared(ctx, tx, req, nil)
}

// DispatchPrepared applies the action sequence as Dispatch does, with the text part
// that PrepareDispatch prepared, or nil.
func (s *Service) DispatchPrepared(
	ctx context.Context,
	tx gorp.Tx,
	req DispatchRequest,
	pass *tree.TextPass,
) (DispatchResponse, error) {
	var g group.Group
	if err := s.internal.NewRetrieve().
		Where(group.MatchKeys(req.Key)).
		Entry(&g).
		Exec(ctx, tx); err != nil {
		return DispatchResponse{}, err
	}
	if g.Scope == resource.TypeChannel {
		return actions.NoneAdded[group.Action](s.tree.DispatchGroup(
			ctx,
			tx,
			req.DispatchKey,
			req.Key,
			pass,
			req.Actions...,
		))
	}
	return actions.NoneAdded[group.Action](
		s.internal.NewWriter(tx).
			WithDispatchKey(req.DispatchKey).
			Apply(ctx, req.Key, req.Actions...),
	)
}

var _ bind.Named = RetrieveRequest{}

// Named implements bind.Named. It returns the groups that the top level of Where
// selects by key, and the groups that ancestors_of names anywhere in Where.
func (r RetrieveRequest) Named() []resource.ID {
	if r.Where == nil {
		return nil
	}
	return append(bind.Keys(r.Where.Key, group.ResourceID), ancestorsOf(*r.Where)...)
}

// ancestorsOf returns the groups that ancestors_of names in w or any of its children.
// A subject must be able to retrieve them, since the reply shows where they sit.
func ancestorsOf(w group.Where) []resource.ID {
	ids := group.ResourceIDs(w.AncestorsOf)
	for _, c := range slices.Concat(w.And, w.Or) {
		ids = append(ids, ancestorsOf(c)...)
	}
	if w.Not != nil {
		ids = append(ids, ancestorsOf(*w.Not)...)
	}
	return ids
}

// Retrieve returns the groups that req selects and that the subject can retrieve.
func (s *Service) Retrieve(
	ctx context.Context,
	snap bind.Snapshot,
	req RetrieveRequest,
) (RetrieveResponse, error) {
	res := RetrieveResponse{Seq: snap.Seq()}
	q, err := ApplyRetrieve(req, s.internal.NewRetrieve().Entries(&res.Groups))
	if err != nil {
		return RetrieveResponse{}, err
	}
	if err = q.Where(bind.Filter(snap, group.Match)).Exec(ctx, snap); err != nil {
		return RetrieveResponse{}, err
	}
	return res, nil
}

type DeleteRequest struct {
	Keys []group.Key `json:"keys"`
}

// Delete deletes the groups with the given keys. It returns a validation error when a
// group holds a member or a group that the request does not name.
func (s *Service) Delete(
	ctx context.Context,
	tx gorp.Tx,
	req DeleteRequest,
) (struct{}, error) {
	return struct{}{}, s.internal.NewWriter(tx).Delete(ctx, req.Keys...)
}
