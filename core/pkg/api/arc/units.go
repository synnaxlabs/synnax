// Copyright 2026 Synnax Labs, Inc.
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
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/validate"
)

// UnitChangesRequest asks what changes when an Arc reads its channels in their units,
// or when a channel gets other labels. It names an Arc or a channel, never both.
type UnitChangesRequest struct {
	// Arc is the Arc that starts to read its channels in their units.
	Arc arc.Key `json:"arc" msgpack:"arc"`
	// Channel is the channel that gets Labels.
	Channel channel.Key `json:"channel" msgpack:"channel"`
	// Labels are the new texts of units of Channel.
	Labels []channel.LabelUnitPayload `json:"labels" msgpack:"labels"`
}

// UnitChangesResponse holds the records whose programs take other numbers.
type UnitChangesResponse struct {
	// Effects are the records that change and that the subject can retrieve.
	Effects []channel.UnitEffect `json:"effects" msgpack:"effects"`
	// Hidden is the number of records that change and that the subject cannot retrieve.
	Hidden int `json:"hidden" msgpack:"hidden"`
}

// subject returns the record that r names, or an error wrapping validate.ErrValidation
// when r does not name exactly one.
func (r UnitChangesRequest) subject() (resource.ID, error) {
	named := r.Arc != uuid.Nil()
	v := validate.New()
	v.Ternary("arc", named == (r.Channel != 0), "must name an Arc or a channel")
	v.Ternary("labels", named && len(r.Labels) > 0, "must be empty for an Arc")
	if err := v.Error(); err != nil {
		return resource.ID{}, err
	}
	if named {
		return arc.ResourceID(r.Arc), nil
	}
	return channel.ResourceID(r.Channel), nil
}

// UnitChanges returns the records whose programs take other numbers, or do not compile,
// with the change that req names. It changes nothing. The subject needs retrieve on the
// record that req names, and the response only counts the other records that the
// subject
// cannot retrieve. It returns an error wrapping validate.ErrValidation when req names
// no single record or a label is not valid, and one wrapping query.ErrNotFound when the
// record does not exist.
func (s *Service) UnitChanges(
	ctx context.Context,
	req UnitChangesRequest,
) (UnitChangesResponse, error) {
	named, err := req.subject()
	if err != nil {
		return UnitChangesResponse{}, err
	}
	var (
		allowed func(resource.ID) bool
		labeled channel.Channel
	)
	if err = s.db.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		subject := auth.GetSubject(ctx)
		if allowed, err = s.rbac.NewEnforcer(snap).Allowed(
			ctx, subject, access.ActionRetrieve,
		); err != nil {
			return err
		}
		if !allowed(named) {
			return access.Denied(subject, access.ActionRetrieve, named)
		}
		if req.Channel != 0 {
			labeled, err = s.labeledChannel(ctx, snap, req)
		}
		return err
	}); err != nil {
		return UnitChangesResponse{}, err
	}
	return resolver.RetryChanged(ctx, func() (UnitChangesResponse, error) {
		if req.Channel != 0 {
			return s.labelChanges(ctx, labeled, allowed)
		}
		effects, err := s.internal.UnitChanges(ctx, req.Arc)
		return visible(effects, allowed), err
	})
}

// visible returns the effects on Arcs that allowed admits, and the number of the
// others.
func visible(
	effects []channel.UnitEffect,
	allowed func(resource.ID) bool,
) UnitChangesResponse {
	res := UnitChangesResponse{Effects: []channel.UnitEffect{}}
	for _, e := range effects {
		if allowed(e.Record) {
			res.Effects = append(res.Effects, e)
		} else {
			res.Hidden++
		}
	}
	return res
}

// labeledChannel returns the channel of req with its labels.
func (s *Service) labeledChannel(
	ctx context.Context,
	snap gorp.Snapshot,
	req UnitChangesRequest,
) (channel.Channel, error) {
	var ch channel.Channel
	if err := s.channel.NewRetrieve().
		Where(channel.MatchKeys(req.Channel)).
		Entry(&ch).
		Exec(ctx, snap); err != nil {
		return channel.Channel{}, err
	}
	for _, l := range req.Labels {
		var err error
		if ch, err = channel.LabelUnit(ch, l.Key, l.Unit); err != nil {
			return channel.Channel{}, validate.PathedError(err, "labels")
		}
	}
	return ch, nil
}

// labelChanges returns the Arcs and the calculations that change with the labels of ch.
func (s *Service) labelChanges(
	ctx context.Context,
	ch channel.Channel,
	allowed func(resource.ID) bool,
) (UnitChangesResponse, error) {
	arcs, err := s.internal.LabelChanges(ctx, ch)
	if err != nil {
		return UnitChangesResponse{}, err
	}
	calculations, hidden, err := s.calculation.LabelChanges(ctx, s.db, ch, allowed)
	if err != nil {
		return UnitChangesResponse{}, err
	}
	res := visible(arcs, allowed)
	res.Effects = append(res.Effects, calculations...)
	res.Hidden += hidden
	return res, nil
}
