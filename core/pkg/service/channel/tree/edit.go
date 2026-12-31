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

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/handle"
)

// Edit is a change of a handle or a move, of channels or of channel folders. Plan,
// Apply, and Prepare take each edit in the same way.
type Edit struct {
	// at, when set, returns the edit that this one stands for, as snap sees it. No
	// other
	// field is then set.
	at func(
		ctx context.Context,
		snap gorp.Snapshot,
		allowed func(resource.ID) (bool, error),
	) (Edit, error)
	// follow is what a new name does to the handle, for the plan.
	follow *impact.Follow
	// kind names the edit in its token, as its API arm does.
	kind string
	// values are what the edit holds beyond its records, for its token.
	values []string
	// channels are the channels that take the place that next returns for each. The
	// channels in a folder that the edit changes keep their folder and handle, so they
	// are not among them.
	channels []channel.Key
	next     func(channel.Channel) channel.Channel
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

// ChangeHandle returns the change of the handle of the channel key to to. It then
// applies edits to the channel, as channel.Writer.Apply does. The plan does not cover
// them, so they must not change the handle, the folder, or the project. A handle that
// another channel or a folder holds, or a change of a built-in channel, fails, as
// channel.Writer.ChangeHandle does.
func (s *Service) ChangeHandle(
	key channel.Key,
	to channel.Handle,
	edits ...channel.Action,
) Edit {
	var (
		keys = []channel.Key{key}
		next = func(c channel.Channel) channel.Channel {
			c.Handle = to
			return c
		}
	)
	return Edit{
		kind:     editChannelChange,
		values:   []string{to},
		channels: keys,
		next:     next,
		records: func(context.Context, gorp.Snapshot) ([]resource.ID, error) {
			return []resource.ID{channel.ResourceID(key)}, nil
		},
		paths: func(ctx context.Context, snap gorp.Snapshot) (*changes, error) {
			return s.nextPaths(ctx, snap, keys, next)
		},
		check: func(
			ctx context.Context,
			snap gorp.Snapshot,
			allowed func(resource.ID) (bool, error),
		) error {
			return s.cfg.Channel.CheckHandle(ctx, snap, key, to, allowed)
		},
		write: func(ctx context.Context, _ gorp.Tx, w channel.Writer) error {
			if len(edits) == 0 {
				return w.ChangeHandle(ctx, key, to, false)
			}
			// One apply sets the handle and the name, so the handle does not follow.
			set := channel.NewSetAction(channel.SetPayload{
				Path: []string{"handle"}, Value: to,
			})
			_, err := w.Apply(ctx, key, append([]channel.Action{set}, edits...)...)
			return err
		},
	}
}

// Rename returns the apply of edits to the channel key, with the change of the handle
// that follows a new name, as channel.Service.Place says. Its plan says what the name
// does to the handle. The edits must not change the handle, the folder, or the project.
func (s *Service) Rename(key channel.Key, edits ...channel.Action) Edit {
	return Edit{at: func(
		ctx context.Context,
		snap gorp.Snapshot,
		allowed func(resource.ID) (bool, error),
	) (Edit, error) {
		next, follow, err := s.cfg.Channel.Follow(ctx, snap, key, allowed, edits...)
		if err != nil {
			return Edit{}, err
		}
		e := s.ChangeHandle(key, next.Handle)
		e.follow = follow
		e.check = passes
		e.write = func(ctx context.Context, _ gorp.Tx, w channel.Writer) error {
			_, err := w.Apply(ctx, key, edits...)
			return err
		}
		return e, nil
	}}
}

// passes is the check of an edit that no other record can refuse.
func passes(
	context.Context, gorp.Snapshot, func(resource.ID) (bool, error),
) error {
	return nil
}

// Move returns the move of the channels keys to the channel folder to, or for nil to
// the top of the project that holds each, or of Global. A folder that is not a channel
// folder fails with a validation error. A channel whose new path holds a channel that
// the plan does not delete fails the move, as channel.Writer.SetGroup does.
func (s *Service) Move(keys []channel.Key, to *group.Key) Edit {
	next := func(c channel.Channel) channel.Channel {
		c.Group = to
		return c
	}
	return Edit{
		kind:     moveChange,
		channels: keys,
		next:     next,
		records: func(ctx context.Context, snap gorp.Snapshot) ([]resource.ID, error) {
			records := channel.ResourceIDsFromKeys(keys)
			if to == nil {
				return records, nil
			}
			_, folder, err := s.channelFolders(ctx, snap, []group.Key{*to})
			return append(records, folder...), err
		},
		paths: func(ctx context.Context, snap gorp.Snapshot) (*changes, error) {
			return s.nextPaths(ctx, snap, keys, next)
		},
		check: func(
			ctx context.Context,
			snap gorp.Snapshot,
			allowed func(resource.ID) (bool, error),
		) error {
			return s.cfg.Channel.CheckMove(ctx, snap, keys, next, allowed)
		},
		write: func(ctx context.Context, _ gorp.Tx, w channel.Writer) error {
			return w.SetGroup(ctx, to, keys...)
		},
	}
}

// ChangeGroupHandle returns the change of the handle of the channel folder key to to.
// It then applies edits to the folder, which must not change the handle or the parent.
// A group that is not a channel folder fails with a validation error. A handle that a
// sibling holds or that breaks the format fails, as group.Writer.ChangeHandle does.
func (s *Service) ChangeGroupHandle(
	key group.Key,
	to handle.Handle,
	edits ...group.Action,
) Edit {
	return Edit{
		kind:   editGroupChange,
		values: []string{to},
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
			places := map[group.Key]place{key: parent.in(to)}
			return s.folderPaths(ctx, snap, places, nil)
		},
		check: func(
			ctx context.Context,
			snap gorp.Snapshot,
			allowed func(resource.ID) (bool, error),
		) error {
			return s.cfg.Group.CheckHandle(ctx, snap, key, to, allowed)
		},
		write: func(ctx context.Context, tx gorp.Tx, _ channel.Writer) error {
			// One apply sets the handle and the name, so the handle does not follow.
			acts := []group.Action{group.NewSetAction(group.SetPayload{
				Path: []string{"handle"}, Value: to,
			})}
			return s.cfg.Group.NewWriter(tx).Apply(ctx, key, append(acts, edits...)...)
		},
	}
}

// RenameGroup returns the apply of edits to the channel folder key, with the change of
// the handle that follows a new name, as group.Service.Follow says. Its plan says what
// the name does to the handle. The edits must not change the handle or the parent. A
// group that is not a channel folder fails with a validation error.
func (s *Service) RenameGroup(key group.Key, edits ...group.Action) Edit {
	return Edit{at: func(
		ctx context.Context,
		snap gorp.Snapshot,
		_ func(resource.ID) (bool, error),
	) (Edit, error) {
		folders, _, err := s.channelFolders(ctx, snap, []group.Key{key})
		if err != nil {
			return Edit{}, err
		}
		next, err := group.Reduce(folders[0], edits...)
		if err != nil {
			return Edit{}, err
		}
		if next, err = s.cfg.Group.Follow(ctx, snap, folders[0], next); err != nil {
			return Edit{}, err
		}
		e := s.ChangeGroupHandle(key, next.Handle)
		if next.Handle != folders[0].Handle {
			e.follow = &impact.Follow{Handle: next.Handle}
		}
		e.check = passes
		e.write = func(ctx context.Context, tx gorp.Tx, _ channel.Writer) error {
			return s.cfg.Group.NewWriter(tx).Apply(ctx, key, edits...)
		}
		return e, nil
	}}
}

// resolved returns the edit that e stands for, as snap sees it, or e itself. allowed is
// that of impact.PlanOptions.
func (e Edit) resolved(
	ctx context.Context,
	snap gorp.Snapshot,
	allowed func(resource.ID) (bool, error),
) (Edit, error) {
	if e.at == nil {
		return e, nil
	}
	return e.at(ctx, snap, allowed)
}

// MoveGroups returns the move of the channel folders groups into the channel folder
// parent, or for nil to the top of the project that holds each, or of Global. A group
// or a parent that is not a channel folder fails with a validation error. A handle that
// a sibling holds, or a move into a folder below itself, fails, as
// group.Writer.SetParent does. Its token holds the parent apart from the groups, so a
// move of a folder into a folder and a move of both to the top differ.
func (s *Service) MoveGroups(groups []group.Key, parent *group.Key) Edit {
	var value string
	if parent != nil {
		value = parent.String()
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
			places := make(map[group.Key]place, len(folders))
			for _, f := range folders {
				to, err := moveTarget(ctx, snap, f.Key, parent)
				if err != nil {
					return nil, err
				}
				dir, err := parentPlace(ctx, snap, to)
				if err != nil {
					return nil, err
				}
				places[f.Key] = dir.in(f.Handle)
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
				to, err := moveTarget(ctx, tx, g, parent)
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

// moveTarget returns the parent that a move to the folder parent gives the folder key.
// A nil parent moves the folder to the top.
func moveTarget(
	ctx context.Context,
	snap gorp.Snapshot,
	key group.Key,
	parent *group.Key,
) (*resource.ID, error) {
	if parent != nil {
		return new(group.ResourceID(*parent)), nil
	}
	return group.TopParent(ctx, snap, key)
}

// MoveToTier returns the move of the channels keys and of the channel folders groups,
// each with every channel and folder in it, to the top of the project to, or of Global
// for nil. A group that is not a channel folder fails with a validation error, and so
// does a handle that a channel or a folder at the new place holds, or that two of the
// moved ones share. A link that the move leaves from one project to another, or from a
// global record to a record of a project, fails the apply, not the plan.
func (s *Service) MoveToTier(
	keys []channel.Key,
	groups []group.Key,
	to *project.Key,
) Edit {
	var (
		value  string
		parent *resource.ID
		next   = func(c channel.Channel) channel.Channel {
			c.Group, c.Project = nil, to
			return c
		}
	)
	if to != nil {
		value, parent = to.String(), new(project.ResourceID(*to))
	}
	return Edit{
		kind:     moveToTierChange,
		values:   []string{value},
		channels: keys,
		next:     next,
		records: func(ctx context.Context, snap gorp.Snapshot) ([]resource.ID, error) {
			_, folders, err := s.channelFolders(ctx, snap, groups)
			return append(channel.ResourceIDsFromKeys(keys), folders...), err
		},
		paths: func(ctx context.Context, snap gorp.Snapshot) (*changes, error) {
			c, err := s.topPaths(ctx, snap, groups, to)
			if err != nil {
				return nil, err
			}
			moved, err := s.nextPaths(ctx, snap, keys, next)
			if err != nil {
				return nil, err
			}
			c.channels, c.gone = moved.channels, moved.gone
			return c, nil
		},
		check: func(
			ctx context.Context,
			snap gorp.Snapshot,
			allowed func(resource.ID) (bool, error),
		) error {
			if err := s.cfg.Channel.CheckMove(
				ctx, snap, keys, next, allowed,
			); err != nil || len(groups) == 0 {
				return err
			}
			arrivals, err := s.cfg.Channel.Arrivals(ctx, snap, keys, next)
			if err != nil {
				return err
			}
			return s.checkTop(ctx, snap, groups, parent, arrivals, allowed)
		},
		write: func(ctx context.Context, tx gorp.Tx, w channel.Writer) error {
			if err := w.MoveToTop(ctx, to, keys...); err != nil {
				return err
			}
			return s.cfg.Group.NewWriter(tx).SetParent(ctx, parent, groups...)
		},
	}
}

// topPaths returns the paths that change when the channel folders groups move to the
// top of the project to, or of Global for nil.
func (s *Service) topPaths(
	ctx context.Context,
	snap gorp.Snapshot,
	groups []group.Key,
	to *project.Key,
) (*changes, error) {
	folders, _, err := s.channelFolders(ctx, snap, groups)
	if err != nil {
		return nil, err
	}
	places := make(map[group.Key]place, len(folders))
	for _, f := range folders {
		places[f.Key] = place{project: lo.FromPtr(to)}.in(f.Handle)
	}
	return s.folderPaths(ctx, snap, places, nil)
}

// checkTop returns the error of a move of the channel folders groups to the top of the
// project parent, or of Global for nil, in one write with the channels in arrivals.
func (s *Service) checkTop(
	ctx context.Context,
	snap gorp.Snapshot,
	groups []group.Key,
	parent *resource.ID,
	arrivals []group.Arrival,
	allowed func(resource.ID) (bool, error),
) error {
	folders, _, err := s.channelFolders(ctx, snap, groups)
	if err != nil {
		return err
	}
	for i := range folders {
		folders[i].Parent = parent
	}
	return group.SiblingError(s.cfg.Group.CheckArrivals(
		ctx, snap, append(arrivals, group.ArrivalsOf(folders...)...), nil, allowed,
	))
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
// whose text does not parse carries a note. A pick that no entry of its record offers
// fails with a validation error. An edit that Apply would refuse fails, but a handle
// whose holder opts.Allowed refuses fails only at the apply. pass is what Prepare
// prepared, or nil.
func (s *Service) Plan(
	ctx context.Context,
	snap gorp.Snapshot,
	e Edit,
	pass *TextPass,
	opts impact.PlanOptions,
) (impact.Plan, error) {
	e, err := e.resolved(ctx, snap, opts.Allowed)
	if err != nil {
		return impact.Plan{}, err
	}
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
// holds only the records and the change of the handle; otherwise it holds the entries
// that it applied.
func (s *Service) Apply(
	ctx context.Context,
	tx gorp.Tx,
	e Edit,
	pass *TextPass,
	opts impact.ApplyOptions,
) (impact.Plan, error) {
	e, err := e.resolved(ctx, tx, opts.Allowed)
	if err != nil {
		return impact.Plan{}, err
	}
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
		return impact.Plan{Records: p.Records, Follow: p.Follow}, nil
	}
	return p, nil
}

// Prepare prepares the text part of the plan of e, outside the write lock, for Plan and
// Apply.
func (s *Service) Prepare(ctx context.Context, e Edit) (*TextPass, error) {
	return s.prepare(ctx, func(snap gorp.Snapshot) (*changes, error) {
		e, err := e.resolved(ctx, snap, nil)
		if err != nil {
			return nil, err
		}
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
	h, err = s.planHeals(ctx, snap, e.channels, e.next, &chosen, opts.Allowed)
	if err != nil {
		return p, h, t, err
	}
	p.Kept, p.Follow = h.kept, e.follow
	c, err := e.paths(ctx, snap)
	if err != nil {
		return p, h, t, err
	}
	p.Entries, t, err = s.mergeTexts(ctx, snap, c, pass, h.entries, &chosen)
	return p, h, t, err
}
