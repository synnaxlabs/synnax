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
	"fmt"
	"maps"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/set"
)

// ungrouping is the plan of an ungroup and what applying it moves.
type ungrouping struct {
	// plan lists each tombstone that drops and the entries of each heal, with no token.
	plan impact.Plan
	// heals are the heals that the moves of the channels make.
	heals healing
	// folders are the folders that the ungroup deletes.
	folders []group.Group
	// moves maps the key of each of folders to the folder that takes its channels and
	// tombstones, or to nil for none.
	moves map[group.Key]*group.Key
	// parents maps the key of each of folders to the parent that takes its child
	// folders.
	parents map[group.Key]*resource.ID
	// channels maps the key of each channel in folders to the folder that takes it, or
	// to nil for none.
	channels map[channel.Key]*group.Key
	text     texting
}

// next returns the channel c after the ungroup.
func (u ungrouping) next(c channel.Channel) channel.Channel {
	c.Group = u.channels[c.Key()]
	return c
}

// PlanUngroup returns the plan of the ungroup of the channel folders groups, as seen by
// snap, and the token that ApplyUngroup checks. Each tombstone in the folders whose new
// path is taken drops: it is an entry with the effect drop and its current path. A
// channel that moves onto the path of a tombstone heals it, as Plan of a Move plans,
// and each record that the heal moves is an entry with the effect retarget. The
// retention rule of each folder, and each record of ServiceConfig.DeletedWith, is an
// entry with the effect delete.
// Each Arc and calculation whose text names a path below the folders is an entry with
// the effect update_text. No entry offers a choice. A group that is not a channel
// folder fails with a validation error, and so does a member whose new path is taken,
// unless allowed refuses the holder of the path: the apply then refuses it. pass is
// what PrepareUngroup prepared, or nil. Plan.Kept counts only the records that allowed
// accepts, or each record when allowed is nil.
func (s *Service) PlanUngroup(
	ctx context.Context,
	snap gorp.Snapshot,
	groups []group.Key,
	pass *TextPass,
	allowed func(resource.ID) (bool, error),
) (impact.Plan, error) {
	u, err := s.planUngroup(ctx, snap, groups, pass, allowed)
	if err != nil {
		return impact.Plan{}, err
	}
	if err = s.checkUngroup(ctx, snap, u, allowed); err != nil {
		return impact.Plan{}, err
	}
	if u.plan.Token, err = s.token(ctx, snap, ungroupChange, u.plan); err != nil {
		return impact.Plan{}, err
	}
	return u.plan, nil
}

// ApplyUngroup ungroups the channel folders groups in tx. It moves their channels,
// child folders, and tombstones to the parent of the outermost of them, edits the text
// that names a path below them, heals each tombstone at a new path of a channel, and
// deletes the folders. It plans the ungroup in tx, as PlanUngroup does, and fails with
// an impact.PlanChangedError before any write when token names another plan. An empty
// token skips the check, and the plan it returns then holds no entries. A member whose
// new path is taken fails the ungroup, as a move does. allowed is the allowed of
// PlanUngroup.
func (s *Service) ApplyUngroup(
	ctx context.Context,
	tx gorp.Tx,
	groups []group.Key,
	pass *TextPass,
	allowed func(resource.ID) (bool, error),
	token string,
) (impact.Plan, error) {
	u, err := s.planUngroup(ctx, tx, groups, pass, allowed)
	if err != nil {
		return impact.Plan{}, err
	}
	if u.plan, err = s.check(ctx, tx, ungroupChange, u.plan, token); err != nil {
		return impact.Plan{}, err
	}
	if err = s.renameAside(ctx, tx, u.folders); err != nil {
		return impact.Plan{}, err
	}
	if err = s.moveMembers(ctx, tx, u); err != nil {
		return impact.Plan{}, err
	}
	w := s.cfg.Channel.NewWriter(tx)
	if err = w.MoveTombstones(ctx, u.moves); err != nil {
		return impact.Plan{}, err
	}
	if err = u.text.apply(ctx, tx, s.cfg.TextHolders); err != nil {
		return impact.Plan{}, err
	}
	if err = u.heals.apply(ctx, w, s.cfg.RecordOf); err != nil {
		return impact.Plan{}, err
	}
	if err = s.cfg.Group.NewWriter(tx).Delete(ctx, groups...); err != nil {
		return impact.Plan{}, err
	}
	if token == "" {
		return impact.Plan{Records: u.plan.Records}, nil
	}
	return u.plan, nil
}

// planUngroup returns the plan of the ungroup of groups, as PlanUngroup describes, with
// no token, and what applying it moves.
func (s *Service) planUngroup(
	ctx context.Context,
	snap gorp.Snapshot,
	groups []group.Key,
	pass *TextPass,
	allowed func(resource.ID) (bool, error),
) (ungrouping, error) {
	folders, ids, err := s.channelFolders(ctx, snap, groups)
	if err != nil {
		return ungrouping{}, err
	}
	u := ungrouping{folders: folders}
	if u.parents, u.moves, err = ungroupMoves(folders); err != nil {
		return ungrouping{}, err
	}
	dropped, err := s.cfg.Channel.DroppedTombstones(ctx, snap, u.moves)
	if err != nil {
		return ungrouping{}, err
	}
	drops, err := s.entries(ctx, snap, dropped, impact.EffectDrop)
	if err != nil {
		return ungrouping{}, err
	}
	rules, err := s.deletedWith(ctx, snap, ids)
	if err != nil {
		return ungrouping{}, err
	}
	var members []channel.Channel
	if err = s.cfg.Channel.NewRetrieve().
		Where(channel.MatchGroups(slices.Collect(maps.Keys(u.moves))...)).
		Entries(&members).
		Exec(ctx, snap); err != nil {
		return ungrouping{}, err
	}
	u.channels = make(map[channel.Key]*group.Key, len(members))
	for _, c := range members {
		u.channels[c.Key()] = u.moves[*c.Group]
	}
	if u.heals, err = s.planHeals(
		ctx, snap, slices.Collect(maps.Keys(u.channels)), u.next, nil, allowed,
	); err != nil {
		return ungrouping{}, err
	}
	c, err := s.ungroupPaths(ctx, snap, u.moves, dropped)
	if err != nil {
		return ungrouping{}, err
	}
	var entries []impact.Entry
	if entries, u.text, err = s.mergeTexts(
		ctx,
		snap,
		c,
		pass,
		slices.Concat(drops, rules, u.heals.entries),
		nil,
	); err != nil {
		return ungrouping{}, err
	}
	u.plan = impact.Plan{Records: ids, Entries: entries, Kept: u.heals.kept}
	return u, nil
}

// checkUngroup returns a validation error when the new path of a channel or child
// folder that u moves is taken, as seen by snap. It passes over a holder that u
// deletes, and one that allowed refuses.
func (s *Service) checkUngroup(
	ctx context.Context,
	snap gorp.Snapshot,
	u ungrouping,
	allowed func(resource.ID) (bool, error),
) error {
	channels, err := s.cfg.Channel.Arrivals(
		ctx, snap, slices.Sorted(maps.Keys(u.channels)), u.next,
	)
	if err != nil {
		return err
	}
	var (
		ids      = make([]resource.ID, len(u.folders))
		gone     = make(set.Set[gorp.Target], len(u.folders))
		children []group.Group
	)
	for i, f := range u.folders {
		ids[i] = f.ResourceID()
		gone.Add(gorp.NewTarget(string(resource.TypeGroup), f.Key))
	}
	if err = s.cfg.Group.NewRetrieve().
		Where(group.MatchParents(ids...)).
		Entries(&children).
		Exec(ctx, snap); err != nil {
		return err
	}
	moving := make([]group.Group, 0, len(children))
	for _, c := range children {
		if _, ungrouped := u.moves[c.Key]; ungrouped {
			continue
		}
		from, err := group.KeyFromResourceID(*c.Parent)
		if err != nil {
			return err
		}
		c.Parent = u.parents[from]
		moving = append(moving, c)
	}
	return group.SiblingError(s.cfg.Group.CheckArrivals(
		ctx,
		snap,
		slices.Concat(group.ArrivalsOf(moving...), channels),
		gone,
		allowed,
	))
}

// ungroupMoves returns, for each of folders, the parent that takes its child folders
// and the folder that takes its channels and tombstones, or nil for none.
func ungroupMoves(
	folders []group.Group,
) (map[group.Key]*resource.ID, map[group.Key]*group.Key, error) {
	byKey := make(map[group.Key]group.Group, len(folders))
	for _, f := range folders {
		byKey[f.Key] = f
	}
	parents := make(map[group.Key]*resource.ID, len(folders))
	moves := make(map[group.Key]*group.Key, len(folders))
	for _, f := range folders {
		var err error
		if parents[f.Key], moves[f.Key], err = outerParent(f, byKey); err != nil {
			return nil, nil, err
		}
	}
	return parents, moves, nil
}

// outerParent returns the parent of the outermost ancestor of f in ungrouped, or of f
// when its parent is not in ungrouped, with that parent's group key, or nil when the
// parent is not a group. A chain of ungrouped folders that comes back to a folder it
// passed, as a v0.62 Core could store, has no parent.
func outerParent(
	f group.Group,
	ungrouped map[group.Key]group.Group,
) (*resource.ID, *group.Key, error) {
	passed := set.New(f.Key)
	for f.Parent != nil && f.Parent.Type == resource.TypeGroup {
		k, err := group.KeyFromResourceID(*f.Parent)
		if err != nil {
			return nil, nil, err
		}
		outer, ok := ungrouped[k]
		if !ok {
			return f.Parent, &k, nil
		}
		if passed.Contains(k) {
			return nil, nil, nil
		}
		passed.Add(k)
		f = outer
	}
	return f.Parent, nil, nil
}

// renameAside renames each of folders in tx to a name made from its key that no sibling
// and no member of any of folders holds, so that a member of the same name can move
// into a parent before the ungroup deletes the folders. A name from the key passes the
// folder name rule when the stored name does not. The names never commit, and the
// delete of the folders drops the batches of the renames.
func (s *Service) renameAside(
	ctx context.Context,
	tx gorp.Tx,
	folders []group.Group,
) error {
	taken := make(set.Set[string])
	for _, f := range folders {
		if err := s.addNamesNear(ctx, tx, f, taken); err != nil {
			return err
		}
	}
	w := s.cfg.Group.NewWriter(tx)
	for _, f := range folders {
		aside := asideName(f.Key.String(), taken)
		taken.Add(aside)
		if err := w.Rename(ctx, f.Key, aside); err != nil {
			return err
		}
	}
	return nil
}

// addNamesNear adds the names of the folders and channels in the parent of f and in f
// to names.
func (s *Service) addNamesNear(
	ctx context.Context,
	tx gorp.Tx,
	f group.Group,
	names set.Set[string],
) error {
	siblings := group.MatchHasParent(false)
	parent := channel.MatchHasGroup(false)
	if f.Parent != nil {
		siblings = group.MatchParents(*f.Parent)
		if f.Parent.Type != resource.TypeGroup {
			// A name at the top of a project clashes with a global one.
			siblings = group.Or(siblings, group.MatchHasParent(false))
		} else {
			k, err := group.KeyFromResourceID(*f.Parent)
			if err != nil {
				return err
			}
			parent = channel.MatchGroups(k)
		}
	}
	for _, filter := range []group.Filter{siblings, group.MatchParents(f.ResourceID())} {
		var near []group.Group
		if err := s.cfg.Group.NewRetrieve().
			Where(filter).
			Entries(&near).
			Exec(ctx, tx); err != nil {
			return err
		}
		for _, n := range near {
			names.Add(n.Name)
		}
	}
	var channels []channel.Channel
	if err := s.cfg.Channel.NewRetrieve().
		Where(channel.Or(parent, channel.MatchGroups(f.Key))).
		Entries(&channels).
		Exec(ctx, tx); err != nil {
		return err
	}
	for _, c := range channels {
		names.Add(c.Name)
	}
	return nil
}

// asideName returns the first of "name (ungrouping)", "name (ungrouping 2)", and so on
// that taken does not hold.
func asideName(name string, taken set.Set[string]) string {
	aside := name + " (ungrouping)"
	for n := 2; taken.Contains(aside); n++ {
		aside = fmt.Sprintf("%s (ungrouping %d)", name, n)
	}
	return aside
}

// moveMembers moves the channels and child folders of each folder of u to the folder
// and parent that take them. A child folder that u ungroups does not move.
func (s *Service) moveMembers(ctx context.Context, tx gorp.Tx, u ungrouping) error {
	var (
		gw      = s.cfg.Group.NewWriter(tx)
		targets []*group.Key
		members [][]channel.Key
	)
	for _, f := range u.folders {
		var children []group.Group
		if err := s.cfg.Group.NewRetrieve().
			Where(group.MatchParents(f.ResourceID())).
			Entries(&children).
			Exec(ctx, tx); err != nil {
			return err
		}
		keys := make([]group.Key, 0, len(children))
		for _, c := range children {
			if _, ungrouped := u.moves[c.Key]; !ungrouped {
				keys = append(keys, c.Key)
			}
		}
		if len(keys) > 0 {
			if err := gw.SetParent(ctx, u.parents[f.Key], keys...); err != nil {
				return err
			}
		}
		var channels []channel.Channel
		if err := s.cfg.Channel.NewRetrieve().
			Where(channel.MatchGroups(f.Key)).
			Entries(&channels).
			Exec(ctx, tx); err != nil {
			return err
		}
		if len(channels) == 0 {
			continue
		}
		to := u.moves[f.Key]
		i := slices.IndexFunc(
			targets,
			func(t *group.Key) bool { return lo.FromPtr(t) == lo.FromPtr(to) },
		)
		if i < 0 {
			i = len(targets)
			targets = append(targets, to)
			members = append(members, nil)
		}
		members[i] = append(members[i], channel.KeysFromChannels(channels)...)
	}
	cw := s.cfg.Channel.NewWriter(tx)
	for i, to := range targets {
		if err := cw.SetGroup(ctx, to, members[i]...); err != nil {
			return err
		}
	}
	return nil
}

// PrepareUngroup prepares the text part of the plan of the ungroup of the channel
// folders groups, outside the write lock, for PlanUngroup and ApplyUngroup.
func (s *Service) PrepareUngroup(
	ctx context.Context,
	groups []group.Key,
) (*TextPass, error) {
	return s.prepare(ctx, func(snap gorp.Snapshot) (*changes, error) {
		folders, _, err := s.channelFolders(ctx, snap, groups)
		if err != nil {
			return nil, err
		}
		_, moves, err := ungroupMoves(folders)
		if err != nil {
			return nil, err
		}
		dropped, err := s.cfg.Channel.DroppedTombstones(ctx, snap, moves)
		if err != nil {
			return nil, err
		}
		return s.ungroupPaths(ctx, snap, moves, dropped)
	})
}

// ungroupPaths returns the change of an ungroup that moves the members of each folder
// of moves to the folder that it maps to, or for nil to the top of its tree, as snap
// sees it. The tombstones of dropped stay at their paths.
func (s *Service) ungroupPaths(
	ctx context.Context,
	snap gorp.Snapshot,
	moves map[group.Key]*group.Key,
	dropped []channel.Tombstone,
) (*changes, error) {
	to := make(map[group.Key]place, len(moves))
	for k, target := range moves {
		p, err := folderPlace(ctx, snap, lo.FromPtrOr(target, k))
		if err != nil {
			return nil, err
		}
		if target == nil {
			p.path = ""
		}
		to[k] = p
	}
	gone := make(set.Set[channel.Key], len(dropped))
	for _, t := range dropped {
		gone.Add(t.Key)
	}
	return s.folderPaths(ctx, snap, to, gone)
}
