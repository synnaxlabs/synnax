// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc

import (
	"context"
	"slices"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/move"
	"github.com/synnaxlabs/x/validate"
)

// AffectedProgramsRequest asks which programs a change affects. It names exactly one
// of Arc, Channel, and Tasks.
type AffectedProgramsRequest struct {
	// Arc is an Arc that starts to read its channels in their units.
	Arc arc.Key `json:"arc" msgpack:"arc"`
	// Channel is a channel that gets Actions.
	Channel channel.Key `json:"channel" msgpack:"channel"`
	// Actions are the edits of Channel.
	Actions []channel.Action `json:"actions" msgpack:"actions"`
	// Tasks are tasks to deploy, in this order.
	Tasks []task.Key `json:"tasks" msgpack:"tasks"`
	// CorrectUnits reports whether the deploy corrects units, as in
	// provision.Writer.CorrectUnits.
	CorrectUnits bool `json:"correct_units" msgpack:"correct_units"`
}

// UnitMove is a channel whose new samples get another unit.
type UnitMove struct {
	Channel channel.Key `json:"channel" msgpack:"channel"`
	// Name is the name of Channel.
	Name string `json:"name" msgpack:"name"`
	// Old is the unit of the stored samples.
	Old string `json:"old" msgpack:"old"`
	// New is the unit of the new samples.
	New string `json:"new" msgpack:"new"`
}

// AffectedProgramsResponse holds the records whose programs a change affects.
type AffectedProgramsResponse struct {
	// Programs are the records that the subject can retrieve.
	Programs []channel.AffectedProgram `json:"programs" msgpack:"programs"`
	// Hidden is the number of records that the subject cannot retrieve.
	Hidden int `json:"hidden" msgpack:"hidden"`
	// UnitMoves are the channels that the change gives another unit, and that the
	// subject can retrieve.
	UnitMoves []UnitMove `json:"unit_moves" msgpack:"unit_moves"`
	// Takes are what the tasks of the request can take from the other tasks that write
	// the same channels, and that the subject can retrieve.
	Takes []move.Take `json:"takes" msgpack:"takes"`
}

// named returns the records that r names, or an error wrapping validate.ErrValidation
// when r does not name one kind.
func (r AffectedProgramsRequest) named() ([]resource.ID, error) {
	var ids []resource.ID
	kinds := 0
	if r.Arc != uuid.Nil() {
		ids, kinds = append(ids, arc.ResourceID(r.Arc)), kinds+1
	}
	if r.Channel != 0 {
		ids, kinds = append(ids, channel.ResourceID(r.Channel)), kinds+1
	}
	if len(r.Tasks) > 0 {
		ids, kinds = append(ids, lo.Map(r.Tasks, func(k task.Key, _ int) resource.ID {
			return task.ResourceID(k)
		})...), kinds+1
	}
	v := validate.New()
	v.Ternary("arc", kinds != 1, "must name an Arc, a channel, or tasks")
	v.Ternary(
		"actions", r.Channel == 0 && len(r.Actions) > 0, "must be empty for no channel",
	)
	v.Ternary(
		"correct_units",
		r.CorrectUnits && len(r.Tasks) == 0,
		"must be false for no tasks",
	)
	return ids, v.Error()
}

// AffectedPrograms returns the programs that take other numbers, lose samples, or do
// not compile, after the change that req names. It changes nothing. The subject needs
// retrieve on each record that req names, and the response only counts the other
// records that the subject cannot retrieve. A task with a slot that refuses the deploy
// changes nothing. AffectedPrograms returns an error wrapping validate.ErrValidation
// when req does not name one kind of record or an action is not valid, and one wrapping
// query.ErrNotFound when a record does not exist.
func (s *Service) AffectedPrograms(
	ctx context.Context,
	req AffectedProgramsRequest,
) (AffectedProgramsResponse, error) {
	named, err := req.named()
	if err != nil {
		return AffectedProgramsResponse{}, err
	}
	var (
		allowed func(resource.ID) bool
		changes channel.Changes
		takes   []move.Take
	)
	if err = s.db.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		subject := auth.GetSubject(ctx)
		if allowed, err = s.rbac.NewEnforcer(snap).Allowed(
			ctx, subject, access.ActionRetrieve,
		); err != nil {
			return err
		}
		for _, id := range named {
			if !allowed(id) {
				return access.Denied(subject, access.ActionRetrieve, id)
			}
		}
		if len(req.Tasks) > 0 {
			if takes, err = s.move.Takes(ctx, snap, req.Tasks, allowed); err != nil {
				return err
			}
			changes, err = s.provision.Changes(ctx, snap, req.Tasks, req.CorrectUnits)
		} else if req.Channel != 0 {
			changes, err = s.editOf(ctx, snap, req)
		}
		return err
	}); err != nil {
		return AffectedProgramsResponse{}, err
	}
	// A compile takes long, and an open snapshot blocks every write.
	res, err := resolver.RetryChanged(ctx, func() (AffectedProgramsResponse, error) {
		if req.Arc != uuid.Nil() {
			arcs, err := s.internal.UnitChanges(ctx, req.Arc)
			return visible(arcs, allowed), err
		}
		return s.affectedBy(ctx, changes, len(req.Tasks) > 0, allowed)
	})
	if err != nil {
		return AffectedProgramsResponse{}, err
	}
	res.Takes = takes
	return res, nil
}

// visible returns the Arcs that allowed admits, and the number of the others.
func visible(
	arcs []channel.AffectedProgram,
	allowed func(resource.ID) bool,
) AffectedProgramsResponse {
	res := AffectedProgramsResponse{
		Programs: []channel.AffectedProgram{}, UnitMoves: []UnitMove{},
	}
	for _, a := range arcs {
		if allowed(a.Record) {
			res.Programs = append(res.Programs, a)
		} else {
			res.Hidden++
		}
	}
	return res
}

// editOf returns the change that the actions of req make to its channel.
func (s *Service) editOf(
	ctx context.Context,
	snap gorp.Snapshot,
	req AffectedProgramsRequest,
) (channel.Changes, error) {
	var ch channel.Channel
	if err := s.channel.NewRetrieve().
		Where(channel.MatchKeys(req.Channel)).
		Entry(&ch).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	next, err := channel.Reduce(ch, req.Actions...)
	if err != nil {
		return nil, validate.PathedError(err, "actions")
	}
	return channel.Changes{{Prev: ch, Next: next}}, nil
}

// affectedBy returns the Arcs, the calculations, and the tasks that changes affect.
// deploy is whether the deploy of a task makes them.
func (s *Service) affectedBy(
	ctx context.Context,
	changes channel.Changes,
	deploy bool,
	allowed func(resource.ID) bool,
) (AffectedProgramsResponse, error) {
	changes, err := s.calculation.Retype(ctx, s.db, changes)
	if err != nil {
		return AffectedProgramsResponse{}, err
	}
	arcs, err := s.internal.AffectedBy(ctx, changes)
	if err != nil {
		return AffectedProgramsResponse{}, err
	}
	calculations, hidden, err := s.calculation.AffectedBy(ctx, s.db, changes, allowed)
	if err != nil {
		return AffectedProgramsResponse{}, err
	}
	var tasks []channel.AffectedProgram
	if err = s.db.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		tasks, err = s.provision.AffectedBy(ctx, snap, changes, deploy)
		return err
	}); err != nil {
		return AffectedProgramsResponse{}, err
	}
	res := visible(slices.Concat(arcs, tasks), allowed)
	res.Programs = append(res.Programs, calculations...)
	res.Hidden += hidden
	for _, c := range changes {
		old, next := c.Prev.UnitText(), c.Next.UnitText()
		if c.Moves() && old != "" && next != "" &&
			allowed(channel.ResourceID(c.Prev.Key())) {
			res.UnitMoves = append(res.UnitMoves, UnitMove{
				Channel: c.Prev.Key(), Name: c.Prev.Name, Old: old, New: next,
			})
		}
	}
	return res, nil
}
