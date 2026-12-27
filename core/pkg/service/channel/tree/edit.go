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
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"golang.org/x/text/unicode/norm"
)

// Edit is a rename or a move of channels or of channel folders. Plan, Apply, and
// Prepare take each edit in the same way.
type Edit struct {
	// kind names the edit in its token, as its API arm does.
	kind string
	// values are what the edit holds beyond its records, for its token.
	values []string
	// moves and renames are the new folder and the new name of each channel, for the
	// heals. A folder edit sets neither: its channels keep their folder and name.
	moves   map[channel.Key]*group.Key
	renames map[channel.Key]string
	// records returns the records that the edit changes, as snap sees them.
	records func(ctx context.Context, snap gorp.Snapshot) ([]resource.ID, error)
	// paths returns the change of the places that text can name.
	paths func(ctx context.Context, snap gorp.Snapshot) (*changes, error)
	// check fails as write does, before any write.
	check func(
		ctx context.Context,
		snap gorp.Snapshot,
		allowed func(resource.ID) (bool, error),
	) error
	// write writes the new places.
	write func(ctx context.Context, tx gorp.Tx, w channel.Writer) error
}

// Rename returns the rename of the channel key to name. It then applies edits to the
// channel, as channel.Writer.Apply does. The plan does not cover them, so they must not
// change the name, the folder, or the project. A name that another channel holds, or
// the rename of a built-in channel, fails, as channel.Writer.Rename does.
func (s *Service) Rename(key channel.Key, name string, edits ...channel.Action) Edit {
	return Edit{
		kind:    renameChange,
		values:  []string{name},
		renames: map[channel.Key]string{key: name},
		records: func(context.Context, gorp.Snapshot) ([]resource.ID, error) {
			return []resource.ID{channel.ResourceID(key)}, nil
		},
		paths: func(ctx context.Context, snap gorp.Snapshot) (*changes, error) {
			return s.renamePaths(ctx, snap, key, name)
		},
		check: func(
			ctx context.Context,
			snap gorp.Snapshot,
			allowed func(resource.ID) (bool, error),
		) error {
			return s.cfg.Channel.CheckRename(ctx, snap, key, name, allowed)
		},
		write: func(ctx context.Context, _ gorp.Tx, w channel.Writer) error {
			err := w.Rename(ctx, key, name, false)
			if err == nil && len(edits) > 0 {
				_, err = w.Apply(ctx, key, edits...)
			}
			return err
		},
	}
}

// Move returns the move of the channels keys to the channel folder to, or for nil to
// the top of the project that holds each, or of Global. A folder that is not a channel
// folder fails with a validation error. A channel whose new path holds a channel that
// the plan does not delete fails the move, as channel.Writer.SetGroup does.
func (s *Service) Move(keys []channel.Key, to *group.Key) Edit {
	moves := make(map[channel.Key]*group.Key, len(keys))
	for _, k := range keys {
		moves[k] = to
	}
	return Edit{
		kind:  moveChange,
		moves: moves,
		records: func(ctx context.Context, snap gorp.Snapshot) ([]resource.ID, error) {
			records := channel.ResourceIDsFromKeys(keys)
			if to == nil {
				return records, nil
			}
			_, folder, err := s.channelFolders(ctx, snap, []group.Key{*to})
			return append(records, folder...), err
		},
		paths: func(ctx context.Context, snap gorp.Snapshot) (*changes, error) {
			return s.movePaths(ctx, snap, keys, to)
		},
		check: func(
			ctx context.Context,
			snap gorp.Snapshot,
			allowed func(resource.ID) (bool, error),
		) error {
			return s.cfg.Channel.CheckMove(ctx, snap, keys, to, allowed)
		},
		write: func(ctx context.Context, _ gorp.Tx, w channel.Writer) error {
			return w.SetGroup(ctx, to, keys...)
		},
	}
}

// RenameGroup returns the rename of the channel folder key to name. A group that is not
// a channel folder fails with a validation error. A name that a sibling holds or that
// the folder name rule refuses fails, as group.Writer.Rename does.
func (s *Service) RenameGroup(key group.Key, name string) Edit {
	return Edit{
		kind:   renameGroupChange,
		values: []string{name},
		records: func(ctx context.Context, snap gorp.Snapshot) ([]resource.ID, error) {
			_, records, err := s.channelFolders(ctx, snap, []group.Key{key})
			return records, err
		},
		paths: func(ctx context.Context, snap gorp.Snapshot) (*changes, error) {
			folders, _, err := s.channelFolders(ctx, snap, []group.Key{key})
			if err != nil {
				return nil, err
			}
			parent, err := parentPlace(ctx, snap, folders[0].Parent)
			if err != nil {
				return nil, err
			}
			to := parent.in(norm.NFC.String(name))
			return s.folderPaths(ctx, snap, map[group.Key]place{key: to}, nil)
		},
		check: func(
			ctx context.Context,
			snap gorp.Snapshot,
			allowed func(resource.ID) (bool, error),
		) error {
			return s.cfg.Group.CheckRename(ctx, snap, key, name, allowed)
		},
		write: func(ctx context.Context, tx gorp.Tx, _ channel.Writer) error {
			return s.cfg.Group.NewWriter(tx).Rename(ctx, key, name)
		},
	}
}

// MoveGroups returns the move of the channel folders groups into the channel folder
// parent, or for nil to the top of the project that holds each, or of Global. A group
// or a parent that is not a channel folder fails with a validation error. A name that a
// sibling holds, or a move into a folder below itself, fails, as group.Writer.SetParent
// does. Its token holds the parent apart from the groups, so a move of a folder into a
// folder and a move of both to the top differ.
func (s *Service) MoveGroups(groups []group.Key, parent *group.Key) Edit {
	var value string
	if parent != nil {
		value = parent.String()
	}
	// target returns the parent that the move gives the folder key.
	target := func(
		ctx context.Context,
		snap gorp.Snapshot,
		key group.Key,
	) (*resource.ID, error) {
		if parent != nil {
			return new(group.ResourceID(*parent)), nil
		}
		return group.TopParent(ctx, snap, key)
	}
	return Edit{
		kind:   moveGroupsChange,
		values: []string{value},
		records: func(ctx context.Context, snap gorp.Snapshot) ([]resource.ID, error) {
			_, records, err := s.channelFolders(ctx, snap, groups)
			if err != nil || parent == nil {
				return records, err
			}
			_, folder, err := s.channelFolders(ctx, snap, []group.Key{*parent})
			return append(records, folder...), err
		},
		paths: func(ctx context.Context, snap gorp.Snapshot) (*changes, error) {
			folders, _, err := s.channelFolders(ctx, snap, groups)
			if err != nil {
				return nil, err
			}
			places, err := movedPlaces(ctx, snap, folders, target)
			if err != nil {
				return nil, err
			}
			return s.folderPaths(ctx, snap, places, nil)
		},
		check: func(
			ctx context.Context,
			snap gorp.Snapshot,
			allowed func(resource.ID) (bool, error),
		) error {
			return s.cfg.Group.CheckMove(ctx, snap, groups, parent, allowed)
		},
		write: func(ctx context.Context, tx gorp.Tx, _ channel.Writer) error {
			w := s.cfg.Group.NewWriter(tx)
			for _, g := range groups {
				to, err := target(ctx, tx, g)
				if err != nil {
					return err
				}
				if err = w.SetParent(ctx, to, g); err != nil {
					return err
				}
			}
			return nil
		},
	}
}

// movedPlaces returns the place of each of folders, as snap sees it, in the parent that
// target gives it.
func movedPlaces(
	ctx context.Context,
	snap gorp.Snapshot,
	folders []group.Group,
	target func(context.Context, gorp.Snapshot, group.Key) (*resource.ID, error),
) (map[group.Key]place, error) {
	places := make(map[group.Key]place, len(folders))
	for _, f := range folders {
		to, err := target(ctx, snap, f.Key)
		if err != nil {
			return nil, err
		}
		dir, err := parentPlace(ctx, snap, to)
		if err != nil {
			return nil, err
		}
		places[f.Key] = dir.in(f.Name)
	}
	return places, nil
}

// Plan returns the plan of e, as seen by snap, with the picks of opts, and the token
// that Apply checks. The token holds the values of e, so the plan of one edit does not
// apply another. A channel that lands on the path of a tombstone heals it. Each record
// that holds the deleted channel through a link that the heal moves is an entry with
// the effect retarget, or keep when picked, and the choices retarget and keep. The
// tombstone is an entry with the effect delete and its path, and offers no choice. A
// record that holds the deleted channel only through links that a heal leaves counts in
// Plan.Kept when opts.Allowed accepts it. Each Arc and calculation whose text names a
// changed path is an entry with the effect update_text, and offers no choice. A record
// whose text does not parse, or holds a raw format string that cannot hold the new
// path, carries a note. A pick that no entry of its record offers fails with a
// validation error. An edit that Apply would refuse fails, but a name whose holder
// opts.Allowed refuses fails only at the apply. pass is what Prepare prepared, or nil.
func (s *Service) Plan(
	ctx context.Context,
	snap gorp.Snapshot,
	e Edit,
	pass *TextPass,
	opts impact.PlanOptions,
) (impact.Plan, error) {
	p, _, _, err := s.plan(ctx, snap, e, pass, opts)
	if err != nil {
		return impact.Plan{}, err
	}
	if err = e.check(ctx, snap, opts.Allowed); err != nil {
		return impact.Plan{}, err
	}
	if p.Token, err = s.token(ctx, snap, e.kind, p, e.values...); err != nil {
		return impact.Plan{}, err
	}
	return p, nil
}

// Apply writes e in tx, edits the text that names a changed path, and heals each
// tombstone at a new path, with the picks of opts, as Plan plans. It plans e in tx, and
// fails with an impact.PlanChangedError before any write when opts.Token names another
// plan. An empty token skips the check. With no picks and no token, the plan it returns
// holds only the records; otherwise it holds the entries that it applied.
func (s *Service) Apply(
	ctx context.Context,
	tx gorp.Tx,
	e Edit,
	pass *TextPass,
	opts impact.ApplyOptions,
) (impact.Plan, error) {
	p, h, t, err := s.plan(
		ctx, tx, e, pass, impact.PlanOptions{Picks: opts.Picks, Allowed: opts.Allowed},
	)
	if err != nil {
		return impact.Plan{}, err
	}
	if p, err = s.check(ctx, tx, e.kind, p, opts.Token, e.values...); err != nil {
		return impact.Plan{}, err
	}
	w := s.cfg.Channel.NewWriter(tx)
	if err = e.write(ctx, tx, w); err != nil {
		return impact.Plan{}, err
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

// Prepare prepares the text part of the plan of e, outside the write lock, for Plan and
// Apply.
func (s *Service) Prepare(ctx context.Context, e Edit) (*TextPass, error) {
	return s.prepare(ctx, func(snap gorp.Snapshot) (*changes, error) {
		return e.paths(ctx, snap)
	})
}

// plan returns the plan of e, as Plan describes, with no token, the heals that applying
// it makes, and its text part, checked against pass.
func (s *Service) plan(
	ctx context.Context,
	snap gorp.Snapshot,
	e Edit,
	pass *TextPass,
	opts impact.PlanOptions,
) (p impact.Plan, h healing, t texting, err error) {
	chosen, err := impact.NewPicks(opts)
	if err != nil {
		return p, h, t, err
	}
	if p.Records, err = e.records(ctx, snap); err != nil {
		return p, h, t, err
	}
	h, err = s.planHeals(ctx, snap, e.moves, e.renames, &chosen, opts.Allowed)
	if err != nil {
		return p, h, t, err
	}
	p.Kept = h.kept
	c, err := e.paths(ctx, snap)
	if err != nil {
		return p, h, t, err
	}
	p.Entries, t, err = s.mergeTexts(ctx, snap, c, pass, h.entries, &chosen)
	return p, h, t, err
}
