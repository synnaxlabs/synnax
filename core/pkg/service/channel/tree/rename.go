// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package tree

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

// PlanRename returns the plan of the rename of the channel key to name, as seen by
// snap, with the picks of opts, and the token that ApplyRename checks. The token holds
// name, so the plan of one name does not apply another. A rename onto the path of a
// tombstone heals it, with the entries that PlanMove gives a heal. Each Arc and
// calculation whose text names the channel is an entry, as PlanRenameGroup lists it. A
// pick that no entry of its record offers fails with a validation error. A name that
// ApplyRename would refuse fails as channel.Service.CheckRename does, so a name whose
// holder opts.Allowed refuses fails only at the apply. pass is what PrepareRename
// prepared, or nil.
func (s *Service) PlanRename(
	ctx context.Context,
	snap gorp.Snapshot,
	key channel.Key,
	name string,
	pass *TextPass,
	opts impact.PlanOptions,
) (impact.Plan, error) {
	chosen, err := impact.NewPicks(opts)
	if err != nil {
		return impact.Plan{}, err
	}
	p, _, _, err := s.planRename(ctx, snap, key, name, pass, chosen, opts.Allowed)
	if err != nil {
		return impact.Plan{}, err
	}
	if err = s.cfg.Channel.CheckRename(ctx, snap, key, name, opts.Allowed); err != nil {
		return impact.Plan{}, err
	}
	if p.Token, err = s.token(ctx, snap, renameChange, p, name); err != nil {
		return impact.Plan{}, err
	}
	return p, nil
}

// ApplyRename renames the channel key to name in tx, edits the text that names it, and
// heals the tombstone at its new path, with the picks of opts, as PlanRename plans. It
// plans the rename in tx, as PlanRename does, and fails with an impact.PlanChangedError
// before any write when opts.Token names another plan. An empty token skips the check.
// With no picks and no token, the plan it returns holds only the records; otherwise it
// holds the entries that it applied. A name that another channel holds, or the rename
// of a built-in channel, fails, as channel.Writer.Rename does. It then applies edits to
// the channel, as channel.Writer.Apply does. The plan does not cover them, so they
// must not change the name or the folder.
func (s *Service) ApplyRename(
	ctx context.Context,
	tx gorp.Tx,
	key channel.Key,
	name string,
	pass *TextPass,
	opts impact.ApplyOptions,
	edits ...channel.Action,
) (impact.Plan, error) {
	chosen, err := impact.NewPicks(impact.PlanOptions{Picks: opts.Picks})
	if err != nil {
		return impact.Plan{}, err
	}
	p, h, t, err := s.planRename(ctx, tx, key, name, pass, chosen, opts.Allowed)
	if err != nil {
		return impact.Plan{}, err
	}
	if p, err = s.check(ctx, tx, renameChange, p, opts.Token, name); err != nil {
		return impact.Plan{}, err
	}
	w := s.cfg.Channel.NewWriter(tx)
	if err = w.Rename(ctx, key, name, false); err != nil {
		return impact.Plan{}, err
	}
	if len(edits) > 0 {
		if _, err = w.Apply(ctx, key, edits...); err != nil {
			return impact.Plan{}, err
		}
	}
	if err = t.apply(ctx, tx, s.cfg.TextHolders); err != nil {
		return impact.Plan{}, err
	}
	if err = h.apply(ctx, w, s.cfg.RecordOf); err != nil {
		return impact.Plan{}, err
	}
	if len(opts.Picks) == 0 && opts.Token == "" {
		return impact.Plan{Records: p.Records}, nil
	}
	return p, nil
}

// PrepareRename prepares the text part of the plan of the rename of the channel key to
// name, outside the write lock, for PlanRename and ApplyRename.
func (s *Service) PrepareRename(
	ctx context.Context,
	key channel.Key,
	name string,
) (*TextPass, error) {
	return s.prepare(ctx, func(snap gorp.Snapshot) (change, error) {
		return s.renamePaths(ctx, snap, key, name)
	})
}

// planRename returns the plan of the rename of key to name with chosen, as PlanRename
// describes, with no token, the heals that applying it makes, and its text part,
// checked against pass. Plan.Kept counts only the records that allowed accepts, or
// each record when allowed is nil.
func (s *Service) planRename(
	ctx context.Context,
	snap gorp.Snapshot,
	key channel.Key,
	name string,
	pass *TextPass,
	chosen impact.Picks,
	allowed func(resource.ID) (bool, error),
) (impact.Plan, healing, texting, error) {
	renames := map[channel.Key]string{key: name}
	h, err := s.planHeals(ctx, snap, nil, renames, &chosen, allowed)
	if err != nil {
		return impact.Plan{}, healing{}, texting{}, err
	}
	c, err := s.renamePaths(ctx, snap, key, name)
	if err != nil {
		return impact.Plan{}, healing{}, texting{}, err
	}
	holders, err := s.checkTexts(ctx, snap, c, pass)
	if err != nil {
		return impact.Plan{}, healing{}, texting{}, err
	}
	entries, t, err := mergeTexts(h.entries, holders, &chosen)
	if err != nil {
		return impact.Plan{}, healing{}, texting{}, err
	}
	records := []resource.ID{channel.ResourceID(key)}
	return impact.Plan{Records: records, Entries: entries, Kept: h.kept}, h, t, nil
}
