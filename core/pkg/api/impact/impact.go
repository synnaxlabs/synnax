// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package impact serves the plan and apply routes of a change to records, such as a
// delete, a move, or a rename.
package impact

import (
	"context"
	"slices"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/tree"
	"github.com/synnaxlabs/synnax/pkg/service/git/unit"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/project/bundle"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/set"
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
	// Channel reads the tombstones of the entries of a plan, and the channel links of
	// an imported file.
	//
	// [REQUIRED]
	Channel *channel.Service
	// Resource decides whether a subject reads the record of each entry of a plan, as
	// the retrieve of resources decides.
	//
	// [REQUIRED]
	Resource *resource.Service
	// ImEx decodes and writes an imported file.
	//
	// [REQUIRED]
	ImEx *imex.Service
	// Status stores which links of an import with no plan the file holds by channel
	// key.
	//
	// [REQUIRED]
	Status *status.Service
	// Applier plans and applies the files of a unit.
	//
	// [REQUIRED]
	Applier *session.Applier
	// GitUnit reads the files of a unit that a pull applies.
	//
	// [REQUIRED]
	GitUnit *unit.Service
	// Bundle plans and applies the copy of a project.
	//
	// [REQUIRED]
	Bundle *bundle.Service
	// DB holds the policies that decide what a copy can name.
	//
	// [REQUIRED]
	DB *gorp.DB
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL]
	alamos.Instrumentation
}

var _ config.Config[ServiceConfig] = ServiceConfig{}

// Override implements config.Config.
func (c ServiceConfig) Override(other ServiceConfig) ServiceConfig {
	c.RBAC = override.Nil(c.RBAC, other.RBAC)
	c.Impact = override.Nil(c.Impact, other.Impact)
	c.Tree = override.Nil(c.Tree, other.Tree)
	c.Channel = override.Nil(c.Channel, other.Channel)
	c.Resource = override.Nil(c.Resource, other.Resource)
	c.ImEx = override.Nil(c.ImEx, other.ImEx)
	c.Status = override.Nil(c.Status, other.Status)
	c.Applier = override.Nil(c.Applier, other.Applier)
	c.GitUnit = override.Nil(c.GitUnit, other.GitUnit)
	c.Bundle = override.Nil(c.Bundle, other.Bundle)
	c.DB = override.Nil(c.DB, other.DB)
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	return c
}

// Validate implements config.Config.
func (c ServiceConfig) Validate() error {
	v := validate.New()
	v.NotNil("rbac", c.RBAC)
	v.NotNil("impact", c.Impact)
	v.NotNil("tree", c.Tree)
	v.NotNil("channel", c.Channel)
	v.NotNil("resource", c.Resource)
	v.NotNil("imex", c.ImEx)
	v.NotNil("status", c.Status)
	v.NotNil("applier", c.Applier)
	v.NotNil("git_unit", c.GitUnit)
	v.NotNil("bundle", c.Bundle)
	v.NotNil("db", c.DB)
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
	case MoveToTierChange:
		ids := slices.Concat(
			channel.ResourceIDsFromKeys(v.Channels),
			group.ResourceIDs(v.Groups),
		)
		if v.Project != nil {
			ids = append(ids, project.ResourceID(*v.Project))
		}
		return ids
	}
	return nil
}

// noPicks fails with a validation error when the request of a folder delete or ungroup
// holds a pick, since their entries offer none.
func noPicks(picks map[string]impact.Effect) error {
	if len(picks) > 0 {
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
	case MoveToTierChange:
		return Response{Variant: MoveToTierResponse{Plan: plan}}
	}
	return Response{Variant: DeleteResponse{Plan: plan}}
}

// parsePicks returns the picks of a request keyed by record. A key that is not a record
// fails with a validation error for the smallest such key, and a pick on a record that
// allowed hides fails with a denial that names no record.
func parsePicks(
	ctx context.Context,
	picks map[string]impact.Effect,
	allowed bind.Retrievable,
) (map[resource.ID]impact.Effect, error) {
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
			"%q is not a record",
			slices.Min(unparsed),
		)
	}
	for id := range parsed {
		if !allowed(id) {
			return nil, deny(ctx, id, allowed)
		}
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

// visible returns a check that accepts a record only when the subject of ctx can read
// it by allowed, as resource.Service.Refuse checks it through snap.
func (s *Service) visible(
	ctx context.Context,
	snap gorp.Snapshot,
	allowed bind.Retrievable,
) func(resource.ID) (bool, error) {
	return func(id resource.ID) (bool, error) {
		err := s.cfg.Resource.Refuse(ctx, snap, allowed, []resource.ID{id})
		if _, ok := errors.AsType[resource.DeniedError](err); ok {
			return false, nil
		}
		return err == nil, err
	}
}

// refuseEntries returns a denial that names no record when p holds an entry whose
// record the subject of ctx cannot read by allowed (resource.Service.Refuse), also a
// key of no live channel, so that a denial does not show which keys hold a channel.
// Else it returns nil. It reads the records from snap.
func (s *Service) refuseEntries(
	ctx context.Context,
	snap gorp.Snapshot,
	p impact.Plan,
	allowed bind.Retrievable,
) error {
	records := make([]resource.ID, len(p.Entries))
	for i, e := range p.Entries {
		records[i] = e.Record
	}
	err := s.cfg.Resource.Refuse(ctx, snap, allowed, records)
	if denied, ok := errors.AsType[resource.DeniedError](err); ok {
		return deny(ctx, denied.Refused, allowed)
	}
	return err
}

// refuse returns the denial of refuseEntries, or a denial that names no record when p,
// the plan of c, holds a folder that the subject cannot retrieve on the path of a
// tombstone entry or, when c changes the channel tree, on the current path of a record
// of p. Else it returns nil. It reads the records, channels, tombstones, and folders
// from snap.
func (s *Service) refuse(
	ctx context.Context,
	snap gorp.Snapshot,
	c Change,
	p impact.Plan,
	allowed bind.Retrievable,
) error {
	if err := s.refuseEntries(ctx, snap, p, allowed); err != nil {
		return err
	}
	var dead []resource.ID
	for _, e := range p.Entries {
		if e.Path != nil {
			dead = append(dead, e.Record)
		}
	}
	groups, err := s.tombstoneFolders(ctx, snap, dead)
	if err != nil {
		return err
	}
	// The token of a tree plan holds the path of each of its records.
	if _, ok := c.Variant.(DeleteChange); !ok {
		if err = s.addRecordFolders(ctx, snap, groups, p.Records); err != nil {
			return err
		}
	}
	if len(groups) == 0 {
		return nil
	}
	paths, err := group.Paths(ctx, snap, groups.Slice()...)
	if err != nil {
		return err
	}
	for _, path := range paths {
		for _, folder := range path {
			if id := folder.ResourceID(); !allowed(id) {
				return deny(ctx, id, allowed)
			}
		}
	}
	return nil
}

// tombstoneFolders returns the folder of each tombstone of dead, as snap sees them.
func (s *Service) tombstoneFolders(
	ctx context.Context,
	snap gorp.Snapshot,
	dead []resource.ID,
) (set.Set[group.Key], error) {
	groups := make(set.Set[group.Key])
	if len(dead) == 0 {
		return groups, nil
	}
	keys, err := channel.KeysFromResourceIDs(dead)
	if err != nil {
		return nil, err
	}
	tombstones, err := s.cfg.Channel.TombstonesOf(ctx, snap, keys...)
	if err != nil {
		return nil, err
	}
	for _, t := range tombstones {
		if t.Group != nil {
			groups.Add(*t.Group)
		}
	}
	return groups, nil
}

// addRecordFolders adds to groups each of records that is a folder, and the folder of
// each of records that is a channel, as snap sees them.
func (s *Service) addRecordFolders(
	ctx context.Context,
	snap gorp.Snapshot,
	groups set.Set[group.Key],
	records []resource.ID,
) error {
	var live []resource.ID
	for _, r := range records {
		if r.Type == resource.TypeChannel {
			live = append(live, r)
			continue
		}
		k, err := group.KeyFromResourceID(r)
		if err != nil {
			return err
		}
		groups.Add(k)
	}
	if len(live) == 0 {
		return nil
	}
	keys, err := channel.KeysFromResourceIDs(live)
	if err != nil {
		return err
	}
	var channels []channel.Channel
	if err = s.cfg.Channel.NewRetrieve().
		Where(channel.MatchKeys(keys...)).
		Entries(&channels).
		Exec(ctx, snap); err != nil {
		return err
	}
	for _, ch := range channels {
		if ch.Group != nil {
			groups.Add(*ch.Group)
		}
	}
	return nil
}

// deny returns the denial of a retrieve of id by the subject of ctx, which names no
// record when allowed hides id.
func deny(ctx context.Context, id resource.ID, allowed bind.Retrievable) error {
	denied := access.Denied(auth.GetSubject(ctx), access.ActionRetrieve, id)
	return bind.Redact(denied, allowed)
}

// PlanHandler returns the plan route on binder. It returns every record that the change
// touches with the subject's picks, under the type of the change. A change that names a
// record the subject cannot retrieve fails before the plan. Outside any lock, it then
// prepares the text part of a change of channel paths, or brings the text index up to
// date before a delete of records. It plans in a snapshot. A pick on a record that the
// subject cannot retrieve, a plan with an entry whose record it cannot read as the
// resource retrieve route reads it, a plan with a tombstone entry whose path passes a
// folder that it cannot retrieve, and a plan of a change to the channel tree with a
// record whose path passes such a folder fail with a denial that names no record.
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

// prepare prepares the text part of the plan of c, or brings the text index up to date
// for a delete of records, so that a plan or an apply under the lock lexes only what
// changed since. It returns nil for a change with no text part. It opens its own
// snapshots, so a caller that holds one deadlocks with a waiting transaction.
func (s *Service) prepare(ctx context.Context, c Change) (*tree.TextPass, error) {
	if e, ok := s.editOf(c); ok {
		return s.cfg.Tree.Prepare(ctx, e)
	}
	switch v := c.Variant.(type) {
	case UngroupGroupsChange:
		return s.cfg.Tree.PrepareUngroup(ctx, v.Groups)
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
	plan, err := s.planOf(ctx, snap, snap.Allowed, req, pass)
	if err != nil {
		return Response{}, err
	}
	if err = s.refuse(ctx, snap, req.Change, plan, snap.Allowed); err != nil {
		return Response{}, err
	}
	return respond(req.Change, plan), nil
}

// planOf returns the plan of req as snap sees it, with the text part prepared as pass
// and no access check on its entries. Picks fail as parsePicks fails them by allowed.
func (s *Service) planOf(
	ctx context.Context,
	snap gorp.Snapshot,
	allowed bind.Retrievable,
	req PlanRequest,
	pass *tree.TextPass,
) (impact.Plan, error) {
	switch v := req.Change.Variant.(type) {
	case DeleteGroupsChange:
		if err := noPicks(req.Picks); err != nil {
			return impact.Plan{}, err
		}
		return s.cfg.Tree.PlanDelete(ctx, snap, v.Groups)
	case UngroupGroupsChange:
		if err := noPicks(req.Picks); err != nil {
			return impact.Plan{}, err
		}
		return s.cfg.Tree.PlanUngroup(
			ctx,
			snap,
			v.Groups,
			pass,
			s.visible(ctx, snap, allowed),
		)
	}
	picks, err := parsePicks(ctx, req.Picks, allowed)
	if err != nil {
		return impact.Plan{}, err
	}
	opts := impact.PlanOptions{Picks: picks, Allowed: s.visible(ctx, snap, allowed)}
	if e, ok := s.editOf(req.Change); ok {
		return s.cfg.Tree.Plan(ctx, snap, e, pass, opts)
	}
	records, err := deleted(req.Change)
	if err != nil {
		return impact.Plan{}, err
	}
	return s.cfg.Impact.Plan(ctx, snap, records, opts)
}

// ApplyHandler returns the apply route on binder. It plans and applies the change and
// checks access on what it wrote, in one transaction, and returns the plan under the
// type of the change. When the delete must stop records first, such as running tasks,
// it runs the write once and rolls it back, then stops them outside any transaction, so
// a write that its checks refuse stops nothing. As the plan route does, it refuses a
// change that names a record the subject cannot retrieve, before it plans. When the
// request holds a token or picks, it refuses as the plan route does before it checks
// the token, stops, or writes, so no other outcome depends on a record that the subject
// cannot retrieve. A denial on a record that the subject cannot retrieve and did not
// name names no record.
func (s *Service) ApplyHandler(
	binder *bind.Service,
) freighter.UnaryHandler[ApplyRequest, Response] {
	apply := s.applyAs(binder, func(req ApplyRequest) ApplyRequest { return req })
	return func(ctx context.Context, req ApplyRequest) (Response, error) {
		plan, err := apply(ctx, req)
		if err != nil {
			return Response{}, err
		}
		return respond(req.Change, plan), nil
	}
}

// DeleteHandler returns on binder the route of a request that deletes the records that
// recordsOf returns for it. It deletes as the apply route does with no token and no
// picks: it stops what must stop first, and it fails when a record that the delete
// keeps holds a record that it removes and must not lose it. The subject needs what
// bind.Write checks, so it needs retrieve on the records only when R is bind.Named.
func (s *Service) DeleteHandler[R any](
	binder *bind.Service,
	recordsOf func(R) []resource.ID,
) freighter.UnaryHandler[R, struct{}] {
	apply := s.applyAs(binder, func(req R) ApplyRequest {
		return ApplyRequest{
			Change: Change{Variant: DeleteChange{Records: recordsOf(req)}},
		}
	})
	return func(ctx context.Context, req R) (struct{}, error) {
		_, err := apply(ctx, req)
		return struct{}{}, err
	}
}

// applyAs returns on binder a handler that applies the request that requestOf returns,
// as ApplyHandler describes, and returns its plan. binder checks access for R.
func (s *Service) applyAs[R any](
	binder *bind.Service,
	requestOf func(R) ApplyRequest,
) freighter.UnaryHandler[R, impact.Plan] {
	stopping := bind.Read(binder, func(
		ctx context.Context,
		snap bind.Snapshot,
		r R,
	) ([]resource.ID, error) {
		return s.stopping(ctx, snap, requestOf(r))
	})
	return func(ctx context.Context, r R) (impact.Plan, error) {
		var (
			visible bind.Retrievable
			req     = requestOf(r)
		)
		ids, err := stopping(ctx, r)
		if err != nil {
			return impact.Plan{}, err
		}
		pass, err := s.prepare(ctx, req.Change)
		if err != nil {
			return impact.Plan{}, err
		}
		apply := func(
			ctx context.Context,
			tx gorp.Tx,
			retrievable bind.Retrievable,
			_ R,
		) (impact.Plan, error) {
			visible = retrievable
			if err := s.refuseApply(ctx, tx, retrievable, req, pass); err != nil {
				return impact.Plan{}, err
			}
			return s.applyOf(ctx, tx, retrievable, req, pass)
		}
		if len(ids) > 0 {
			// A write that its checks refuse must stop nothing, so it runs once and
			// rolls back before the stop.
			if err = bind.RehearseRetrievable(binder, apply)(ctx, r); err != nil {
				return impact.Plan{}, bind.Redact(err, visible)
			}
			if err = s.cfg.Impact.Stop(ctx, ids); err != nil {
				return impact.Plan{}, err
			}
		}
		plan, err := bind.WriteRetrievable(binder, apply)(ctx, r)
		if err != nil {
			return impact.Plan{}, bind.Redact(err, visible)
		}
		return plan, nil
	}
}

// editOf returns the edit of the channel tree that c asks for, or false when c is a
// delete or an ungroup.
func (s *Service) editOf(c Change) (tree.Edit, bool) {
	switch v := c.Variant.(type) {
	case MoveChannelsChange:
		return s.cfg.Tree.Move(v.Channels, v.Group), true
	case RenameChannelChange:
		return s.cfg.Tree.Rename(v.Channel, v.Name, editsOf(v)...), true
	case RenameGroupChange:
		return s.cfg.Tree.RenameGroup(v.Group, v.Name), true
	case MoveGroupsChange:
		return s.cfg.Tree.MoveGroups(v.Groups, v.Parent), true
	case MoveToTierChange:
		return s.cfg.Tree.MoveToTier(v.Channels, v.Groups, v.Project), true
	}
	return tree.Edit{}, false
}

// editsOf returns the edits that c makes to its channel besides the rename.
func editsOf(c RenameChannelChange) []channel.Action {
	var edits []channel.Action
	if c.Description != nil {
		edits = append(edits, channel.NewSetAction(channel.SetPayload{
			Path:  []string{"description"},
			Value: *c.Description,
		}))
	}
	if c.DataType != nil {
		edits = append(edits, channel.NewSetAction(channel.SetPayload{
			Path:  []string{"data_type"},
			Value: *c.DataType,
		}))
	}
	return edits
}

// refuseApply plans req in snap with the text part prepared as pass, and returns the
// denial that the plan route gives that plan, or nil. An apply with no token and no
// picks returns no entries, so it refuses nothing.
func (s *Service) refuseApply(
	ctx context.Context,
	snap gorp.Snapshot,
	allowed bind.Retrievable,
	req ApplyRequest,
	pass *tree.TextPass,
) error {
	if req.Token == "" && len(req.Picks) == 0 {
		return nil
	}
	plan, err := s.planOf(
		ctx,
		snap,
		allowed,
		PlanRequest{Change: req.Change, Picks: req.Picks},
		pass,
	)
	if err != nil {
		return err
	}
	return s.refuse(ctx, snap, req.Change, plan, allowed)
}

// applyOf applies req in tx with the text part prepared as pass, and returns its plan
// with no access check on its entries. Picks fail as parsePicks fails them by allowed.
func (s *Service) applyOf(
	ctx context.Context,
	tx gorp.Tx,
	allowed bind.Retrievable,
	req ApplyRequest,
	pass *tree.TextPass,
) (impact.Plan, error) {
	switch v := req.Change.Variant.(type) {
	case DeleteGroupsChange:
		if err := noPicks(req.Picks); err != nil {
			return impact.Plan{}, err
		}
		return s.cfg.Tree.ApplyDelete(ctx, tx, v.Groups, req.Token)
	case UngroupGroupsChange:
		if err := noPicks(req.Picks); err != nil {
			return impact.Plan{}, err
		}
		return s.cfg.Tree.ApplyUngroup(
			ctx,
			tx,
			v.Groups,
			pass,
			s.visible(ctx, tx, allowed),
			req.Token,
		)
	}
	picks, err := parsePicks(ctx, req.Picks, allowed)
	if err != nil {
		return impact.Plan{}, err
	}
	opts := impact.ApplyOptions{
		Token:   req.Token,
		Picks:   picks,
		Allowed: s.visible(ctx, tx, allowed),
	}
	if e, ok := s.editOf(req.Change); ok {
		return s.cfg.Tree.Apply(ctx, tx, e, pass, opts)
	}
	records, err := deleted(req.Change)
	if err != nil {
		return impact.Plan{}, err
	}
	return s.cfg.Impact.Apply(ctx, tx, records, opts)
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
		RenameChannelChange, RenameGroupChange, MoveGroupsChange, MoveToTierChange:
		return nil, nil
	}
	records, err := deleted(req.Change)
	if err != nil {
		return nil, err
	}
	picks, err := parsePicks(ctx, req.Picks, snap.Allowed)
	if err != nil {
		return nil, err
	}
	return s.cfg.Impact.Stopping(ctx, snap, records, impact.ApplyOptions{
		Token: req.Token,
		Picks: picks,
	})
}
