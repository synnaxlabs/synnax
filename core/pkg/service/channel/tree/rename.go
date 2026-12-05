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
// calculated channel whose text names the channel is an entry, as PlanRenameGroup lists
// it. A pick that its entry does not offer fails with a validation error. pass is what
// PrepareRename prepared, or nil.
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
	p, _, _, err := s.planRename(ctx, snap, key, name, pass, chosen, opts.Visible)
	if err != nil {
		return impact.Plan{}, err
	}
	p.Token = impact.Token(renameChange, p.Records, p, name)
	return p, nil
}

// ApplyRename renames the channel key to name in tx, edits the text that names it, and
// heals the tombstone at its new path, with the picks of opts, as PlanRename plans. It
// plans the rename in tx, as PlanRename does, and fails with an impact.PlanChangedError
// before any write when opts.Token names another plan. An empty token skips the check,
// and the plan it returns then holds only the records. A name that another channel
// holds, or the rename of a built-in channel, fails, as channel.Writer.Rename does.
func (s *Service) ApplyRename(
	ctx context.Context,
	tx gorp.Tx,
	key channel.Key,
	name string,
	pass *TextPass,
	opts impact.ApplyOptions,
) (impact.Plan, error) {
	chosen, err := impact.NewPicks(impact.PlanOptions{
		Picks:   opts.Picks,
		Hidden:  opts.Hidden,
		Visible: opts.Visible,
	})
	if err != nil {
		return impact.Plan{}, err
	}
	p, h, t, err := s.planRename(ctx, tx, key, name, pass, chosen, opts.Visible)
	if err != nil {
		return impact.Plan{}, err
	}
	if opts.Token != "" {
		if t := impact.Token(renameChange, p.Records, p, name); t != opts.Token {
			p.Token = t
			return impact.Plan{}, impact.PlanChangedError{Plan: p}
		}
		p.Token = opts.Token
	}
	w := s.cfg.Channel.NewWriter(tx)
	if err = w.Rename(ctx, key, name, false); err != nil {
		return impact.Plan{}, err
	}
	if err = t.apply(ctx, tx, s.cfg.TextHolders); err != nil {
		return impact.Plan{}, err
	}
	if err = h.apply(ctx, w, s.cfg.RecordOf); err != nil {
		return impact.Plan{}, err
	}
	if opts.Token == "" {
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
// checked against pass.
func (s *Service) planRename(
	ctx context.Context,
	snap gorp.Snapshot,
	key channel.Key,
	name string,
	pass *TextPass,
	chosen impact.Picks,
	visible func(resource.ID) bool,
) (impact.Plan, healing, texting, error) {
	renames := map[channel.Key]string{key: name}
	h, err := s.planHeals(ctx, snap, nil, renames, &chosen, visible)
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
	entries, t, err := mergeTexts(h.entries, holders, &chosen, true)
	if err != nil {
		return impact.Plan{}, healing{}, texting{}, err
	}
	records := []resource.ID{channel.ResourceID(key)}
	p := impact.Seen(impact.Plan{Entries: entries, Kept: h.kept}, records, visible)
	p.Hidden.Delete += h.hidden
	return p, h, t, nil
}
