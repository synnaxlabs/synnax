// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package impact serves the plan and apply routes of the delete of records.
package impact

import (
	"context"
	"slices"

	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/tree"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
)

// ServiceConfig is the configuration for the impact API service.
type ServiceConfig struct {
	// RBAC checks which records a subject may see.
	//
	// [REQUIRED]
	RBAC *rbac.Service
	// Impact plans and applies the delete of records.
	//
	// [REQUIRED]
	Impact *impact.Service
	// Tree plans and applies the delete, ungroup, rename, and move of channel folders,
	// and the rename and move of channels.
	//
	// [REQUIRED]
	Tree *tree.Service
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.RBAC = override.Nil(c.RBAC, other.RBAC)
	c.Impact = override.Nil(c.Impact, other.Impact)
	c.Tree = override.Nil(c.Tree, other.Tree)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New("api.impact")
	v.NotNil("rbac", c.RBAC)
	v.NotNil("impact", c.Impact)
	v.NotNil("tree", c.Tree)
	return v.Error()
}

// Service serves the plan and apply routes.
type Service struct{ cfg ServiceConfig }

// NewService opens a Service from cfgs.
func NewService(cfgs ...ServiceConfig) (*Service, error) {
	cfg, err := config.New(ServiceConfig{}, cfgs...)
	if err != nil {
		return nil, err
	}
	return &Service{cfg: cfg}, nil
}

// Named implements bind.Named: the subject needs retrieve on each record it names.
func (r PlanRequest) Named() []resource.ID { return named(r.Change) }

// Named implements bind.Named, as PlanRequest does.
func (r ApplyRequest) Named() []resource.ID { return named(r.Change) }

// named returns the records that c names.
func named(c Change) []resource.ID {
	switch v := c.Variant.(type) {
	case DeleteChange:
		return v.Records
	case DeleteGroupsChange:
		return group.ResourceIDs(v.Groups)
	case UngroupGroupsChange:
		return group.ResourceIDs(v.Groups)
	case MoveChannelsChange:
		ids := channel.ResourceIDsFromKeys(v.Channels)
		if v.Group != nil {
			ids = append(ids, group.ResourceID(*v.Group))
		}
		return ids
	case RenameChannelChange:
		return []resource.ID{channel.ResourceID(v.Channel)}
	case RenameGroupChange:
		return []resource.ID{group.ResourceID(v.Group)}
	case MoveGroupsChange:
		ids := group.ResourceIDs(v.Groups)
		if v.Parent != nil {
			ids = append(ids, group.ResourceID(*v.Parent))
		}
		return ids
	}
	return nil
}

// noPicks fails with a validation error when the request of a folder delete or ungroup
// holds a pick, since their entries offer none.
func noPicks(picks map[string]impact.Effect, hidden *impact.Effect) error {
	if len(picks) > 0 || hidden != nil {
		return errors.Wrap(
			validate.ErrValidation,
			"a folder delete or ungroup takes no picks",
		)
	}
	return nil
}

// respond returns plan under the type of c.
func respond(c Change, plan impact.Plan) Response {
	switch c.Variant.(type) {
	case DeleteGroupsChange:
		return Response{Variant: DeleteGroupsResponse{Plan: plan}}
	case UngroupGroupsChange:
		return Response{Variant: UngroupGroupsResponse{Plan: plan}}
	case MoveChannelsChange:
		return Response{Variant: MoveChannelsResponse{Plan: plan}}
	case RenameChannelChange:
		return Response{Variant: RenameChannelResponse{Plan: plan}}
	case RenameGroupChange:
		return Response{Variant: RenameGroupResponse{Plan: plan}}
	case MoveGroupsChange:
		return Response{Variant: MoveGroupsResponse{Plan: plan}}
	}
	return Response{Variant: DeleteResponse{Plan: plan}}
}

// parsePicks returns the picks of a request keyed by record. A key that is not a record
// fails with a validation error for the smallest such key.
func parsePicks(picks map[string]impact.Effect) (map[resource.ID]impact.Effect, error) {
	if len(picks) == 0 {
		return nil, nil
	}
	parsed := make(map[resource.ID]impact.Effect, len(picks))
	var unparsed []string
	for text, pick := range picks {
		id, err := resource.ParseID(text)
		if err != nil {
			unparsed = append(unparsed, text)
			continue
		}
		parsed[id] = pick
	}
	if len(unparsed) > 0 {
		return nil, errors.Wrapf(
			validate.ErrValidation,
			"%s is not a record",
			slices.Min(unparsed),
		)
	}
	return parsed, nil
}

// deleted returns the records that c deletes. Any other change fails with a
// validation error.
func deleted(c Change) ([]resource.ID, error) {
	d, ok := c.Variant.(DeleteChange)
	if !ok {
		return nil, errors.Wrap(validate.ErrValidation, "unknown change")
	}
	return d.Records, nil
}

// PlanHandler returns the plan route on binder. It returns every record that the change
// touches with the subject's picks, with an entry for each that the subject can
// retrieve and a count of the others, under the type of the change. It refuses a change
// that names a record the subject cannot retrieve before it plans, then prepares the
// text part of a change of channel paths outside any lock, then plans in a snapshot.
func (s *Service) PlanHandler(
	binder *bind.Service,
) freighter.UnaryHandler[PlanRequest, Response] {
	check := bind.Read(binder, func(
		context.Context,
		bind.Snapshot,
		PlanRequest,
	) (Response, error) {
		return Response{}, nil
	})
	return func(ctx context.Context, req PlanRequest) (Response, error) {
		if _, err := check(ctx, req); err != nil {
			return Response{}, err
		}
		pass, err := s.prepare(ctx, req.Change)
		if err != nil {
			return Response{}, err
		}
		return bind.Read(binder, func(
			ctx context.Context,
			snap bind.Snapshot,
			req PlanRequest,
		) (Response, error) {
			return s.plan(ctx, snap, req, pass)
		})(ctx, req)
	}
}

// prepare prepares the text part of the plan of c outside the write lock, or brings
// the text index up to date for a delete of records, so that a plan or an apply under
// the lock lexes only what changed since. It returns nil for a change with no text
// part.
func (s *Service) prepare(ctx context.Context, c Change) (*tree.TextPass, error) {
	switch v := c.Variant.(type) {
	case UngroupGroupsChange:
		return s.cfg.Tree.PrepareUngroup(ctx, v.Groups)
	case MoveChannelsChange:
		return s.cfg.Tree.PrepareMove(ctx, v.Channels, v.Group)
	case RenameChannelChange:
		return s.cfg.Tree.PrepareRename(ctx, v.Channel, v.Name)
	case RenameGroupChange:
		return s.cfg.Tree.PrepareRenameGroup(ctx, v.Group, v.Name)
	case MoveGroupsChange:
		return s.cfg.Tree.PrepareMoveGroups(ctx, v.Groups, v.Parent)
	case DeleteChange:
		return nil, s.cfg.Tree.Refresh(ctx)
	}
	return nil, nil
}

// plan returns the plan of req as snap sees it, as PlanHandler describes, with the text
// part prepared as pass.
func (s *Service) plan(
	ctx context.Context,
	snap bind.Snapshot,
	req PlanRequest,
	pass *tree.TextPass,
) (Response, error) {
	switch v := req.Change.Variant.(type) {
	case DeleteGroupsChange:
		if err := noPicks(req.Picks, req.Hidden); err != nil {
			return Response{}, err
		}
		plan, err := s.cfg.Tree.PlanDelete(ctx, snap, v.Groups, snap.Allowed)
		if err != nil {
			return Response{}, err
		}
		return respond(req.Change, plan), nil
	case UngroupGroupsChange:
		if err := noPicks(req.Picks, req.Hidden); err != nil {
			return Response{}, err
		}
		plan, err := s.cfg.Tree.PlanUngroup(ctx, snap, v.Groups, pass, snap.Allowed)
		if err != nil {
			return Response{}, err
		}
		return respond(req.Change, plan), nil
	case MoveChannelsChange:
		picks, err := parsePicks(req.Picks)
		if err != nil {
			return Response{}, err
		}
		plan, err := s.cfg.Tree.PlanMove(
			ctx,
			snap,
			v.Channels,
			v.Group,
			pass,
			impact.PlanOptions{
				Picks:   picks,
				Hidden:  req.Hidden,
				Visible: snap.Allowed,
			},
		)
		if err != nil {
			return Response{}, err
		}
		return respond(req.Change, plan), nil
	case RenameChannelChange:
		picks, err := parsePicks(req.Picks)
		if err != nil {
			return Response{}, err
		}
		plan, err := s.cfg.Tree.PlanRename(
			ctx,
			snap,
			v.Channel,
			v.Name,
			pass,
			impact.PlanOptions{
				Picks:   picks,
				Hidden:  req.Hidden,
				Visible: snap.Allowed,
			},
		)
		if err != nil {
			return Response{}, err
		}
		return respond(req.Change, plan), nil
	case RenameGroupChange:
		picks, err := parsePicks(req.Picks)
		if err != nil {
			return Response{}, err
		}
		plan, err := s.cfg.Tree.PlanRenameGroup(
			ctx,
			snap,
			v.Group,
			v.Name,
			pass,
			impact.PlanOptions{
				Picks:   picks,
				Hidden:  req.Hidden,
				Visible: snap.Allowed,
			},
		)
		if err != nil {
			return Response{}, err
		}
		return respond(req.Change, plan), nil
	case MoveGroupsChange:
		picks, err := parsePicks(req.Picks)
		if err != nil {
			return Response{}, err
		}
		plan, err := s.cfg.Tree.PlanMoveGroups(
			ctx,
			snap,
			v.Groups,
			v.Parent,
			pass,
			impact.PlanOptions{
				Picks:   picks,
				Hidden:  req.Hidden,
				Visible: snap.Allowed,
			},
		)
		if err != nil {
			return Response{}, err
		}
		return respond(req.Change, plan), nil
	}
	records, err := deleted(req.Change)
	if err != nil {
		return Response{}, err
	}
	picks, err := parsePicks(req.Picks)
	if err != nil {
		return Response{}, err
	}
	plan, err := s.cfg.Impact.Plan(ctx, snap, records, impact.PlanOptions{
		Picks:   picks,
		Hidden:  req.Hidden,
		Visible: snap.Allowed,
	})
	if err != nil {
		return Response{}, err
	}
	return Response{Variant: DeleteResponse{Plan: plan}}, nil
}

// ApplyHandler returns the apply route on binder. It plans and applies the change and
// checks access on what it wrote, in one transaction, and returns the plan under the
// type of the change. When the delete must stop records first, such as running tasks,
// it runs the write once and rolls it back, then stops them outside any transaction, so
// a write that its checks refuse stops nothing. As the plan route does, it refuses a
// change that names a record the subject cannot retrieve, before it plans. A denial on
// a record that the subject cannot retrieve and did not name names no record.
func (s *Service) ApplyHandler(
	binder *bind.Service,
) freighter.UnaryHandler[ApplyRequest, Response] {
	return func(ctx context.Context, req ApplyRequest) (Response, error) {
		var (
			visible bind.Retrievable
			pass    *tree.TextPass
		)
		apply := func(
			ctx context.Context,
			tx gorp.Tx,
			retrievable bind.Retrievable,
			req ApplyRequest,
		) (impact.Plan, error) {
			visible = retrievable
			switch v := req.Change.Variant.(type) {
			case DeleteGroupsChange:
				if err := noPicks(req.Picks, req.Hidden); err != nil {
					return impact.Plan{}, err
				}
				return s.cfg.Tree.ApplyDelete(ctx, tx, v.Groups, req.Token, retrievable)
			case UngroupGroupsChange:
				if err := noPicks(req.Picks, req.Hidden); err != nil {
					return impact.Plan{}, err
				}
				return s.cfg.Tree.ApplyUngroup(
					ctx,
					tx,
					v.Groups,
					pass,
					req.Token,
					retrievable,
				)
			case MoveChannelsChange:
				picks, err := parsePicks(req.Picks)
				if err != nil {
					return impact.Plan{}, err
				}
				return s.cfg.Tree.ApplyMove(
					ctx,
					tx,
					v.Channels,
					v.Group,
					pass,
					impact.ApplyOptions{
						Token:   req.Token,
						Picks:   picks,
						Hidden:  req.Hidden,
						Visible: retrievable,
					},
				)
			case RenameChannelChange:
				picks, err := parsePicks(req.Picks)
				if err != nil {
					return impact.Plan{}, err
				}
				return s.cfg.Tree.ApplyRename(
					ctx,
					tx,
					v.Channel,
					v.Name,
					pass,
					impact.ApplyOptions{
						Token:   req.Token,
						Picks:   picks,
						Hidden:  req.Hidden,
						Visible: retrievable,
					},
				)
			case RenameGroupChange:
				picks, err := parsePicks(req.Picks)
				if err != nil {
					return impact.Plan{}, err
				}
				return s.cfg.Tree.ApplyRenameGroup(
					ctx,
					tx,
					v.Group,
					v.Name,
					pass,
					impact.ApplyOptions{
						Token:   req.Token,
						Picks:   picks,
						Hidden:  req.Hidden,
						Visible: retrievable,
					},
				)
			case MoveGroupsChange:
				picks, err := parsePicks(req.Picks)
				if err != nil {
					return impact.Plan{}, err
				}
				return s.cfg.Tree.ApplyMoveGroups(
					ctx,
					tx,
					v.Groups,
					v.Parent,
					pass,
					impact.ApplyOptions{
						Token:   req.Token,
						Picks:   picks,
						Hidden:  req.Hidden,
						Visible: retrievable,
					},
				)
			}
			records, err := deleted(req.Change)
			if err != nil {
				return impact.Plan{}, err
			}
			picks, err := parsePicks(req.Picks)
			if err != nil {
				return impact.Plan{}, err
			}
			return s.cfg.Impact.Apply(ctx, tx, records, impact.ApplyOptions{
				Token:   req.Token,
				Picks:   picks,
				Hidden:  req.Hidden,
				Visible: retrievable,
			})
		}
		ids, err := bind.Read(binder, s.stopping)(ctx, req)
		if err != nil {
			return Response{}, err
		}
		if pass, err = s.prepare(ctx, req.Change); err != nil {
			return Response{}, err
		}
		if len(ids) > 0 {
			// A write that its checks refuse must stop nothing, so it runs once and
			// rolls back before the stop.
			if err = bind.RehearseRetrievable(binder, apply)(ctx, req); err != nil {
				return Response{}, bind.Redact(err, visible)
			}
			if err = s.cfg.Impact.Stop(ctx, ids); err != nil {
				return Response{}, err
			}
		}
		plan, err := bind.WriteRetrievable(binder, apply)(ctx, req)
		if err != nil {
			return Response{}, bind.Redact(err, visible)
		}
		return respond(req.Change, plan), nil
	}
}

// stopping returns the records that the delete of req must stop before it deletes, as
// impact.Service.Stopping does.
func (s *Service) stopping(
	ctx context.Context,
	snap bind.Snapshot,
	req ApplyRequest,
) ([]resource.ID, error) {
	switch req.Change.Variant.(type) {
	case DeleteGroupsChange, UngroupGroupsChange, MoveChannelsChange,
		RenameChannelChange, RenameGroupChange, MoveGroupsChange:
		return nil, nil
	}
	records, err := deleted(req.Change)
	if err != nil {
		return nil, err
	}
	picks, err := parsePicks(req.Picks)
	if err != nil {
		return nil, err
	}
	return s.cfg.Impact.Stopping(ctx, snap, records, impact.ApplyOptions{
		Token:   req.Token,
		Picks:   picks,
		Hidden:  req.Hidden,
		Visible: snap.Allowed,
	})
}
