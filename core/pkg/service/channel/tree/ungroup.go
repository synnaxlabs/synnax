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
}

// PlanUngroup returns the plan of the ungroup of the channel folders groups, as seen by
// snap, and the token that ApplyUngroup checks. Each tombstone in the folders whose new
// path is taken drops: it is an entry with the effect drop and its current path. A
// channel that moves onto the path of a tombstone heals it, as PlanMove plans, and each
// record that the heal moves is an entry with the effect retarget. A free index that a
// move deletes is an entry with the effect delete, as PlanMove plans. No entry offers a
// choice. An entry whose record or path visible hides counts in Plan.Hidden. A group
// that is not a channel folder fails with a validation error.
func (s *Service) PlanUngroup(
	ctx context.Context,
	snap gorp.Snapshot,
	groups []group.Key,
	visible func(resource.ID) bool,
) (impact.Plan, error) {
	u, err := s.planUngroup(ctx, snap, groups, visible)
	if err != nil {
		return impact.Plan{}, err
	}
	u.plan.Token = impact.Token(ungroupChange, u.plan.Records, u.plan)
	return u.plan, nil
}

// ApplyUngroup ungroups the channel folders groups in tx. It moves their channels,
// child folders, and tombstones to the parent of the outermost of them, heals each
// tombstone at a new path of a channel, deletes each free index that the plan lists,
// and deletes the folders. It plans the ungroup in tx, as PlanUngroup does, and fails
// with an impact.PlanChangedError before any write when token names another plan. An
// empty token skips the check, and the plan it returns then holds no entries. A member
// whose new path is taken fails the ungroup, as a move does.
func (s *Service) ApplyUngroup(
	ctx context.Context,
	tx gorp.Tx,
	groups []group.Key,
	token string,
	visible func(resource.ID) bool,
) (impact.Plan, error) {
	u, err := s.planUngroup(ctx, tx, groups, visible)
	if err != nil {
		return impact.Plan{}, err
	}
	if token != "" {
		if t := impact.Token(ungroupChange, u.plan.Records, u.plan); t != token {
			u.plan.Token = t
			return impact.Plan{}, impact.PlanChangedError{Plan: u.plan}
		}
		u.plan.Token = token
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
	visible func(resource.ID) bool,
) (ungrouping, error) {
	folders, ids, err := s.channelFolders(ctx, snap, groups)
	if err != nil {
		return ungrouping{}, err
	}
	byKey := make(map[group.Key]group.Group, len(folders))
	for _, f := range folders {
		byKey[f.Key] = f
	}
	u := ungrouping{
		folders: folders,
		moves:   make(map[group.Key]*group.Key, len(folders)),
		parents: make(map[group.Key]*resource.ID, len(folders)),
	}
	for _, f := range folders {
		if u.parents[f.Key], u.moves[f.Key], err = outerParent(f, byKey); err != nil {
			return ungrouping{}, err
		}
	}
	dropped, err := s.cfg.Channel.DroppedTombstones(ctx, snap, u.moves)
	if err != nil {
		return ungrouping{}, err
	}
	shown, hidden, err := s.entries(ctx, snap, dropped, impact.EffectDrop, visible)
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
	moves := make(map[channel.Key]*group.Key, len(members))
	for _, c := range members {
		moves[c.Key()] = u.moves[*c.Group]
	}
	if u.heals, err = s.planHeals(ctx, snap, moves, nil, nil, visible); err != nil {
		return ungrouping{}, err
	}
	entries := slices.Concat(shown, u.heals.entries)
	slices.SortFunc(entries, impact.CompareEntries)
	u.plan = impact.Seen(
		impact.Plan{Entries: entries, Kept: u.heals.kept},
		ids,
		visible,
	)
	u.plan.Hidden.Drop += uint32(len(hidden))
	u.plan.Hidden.Delete += u.heals.hidden
	return u, nil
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
		if f.Parent.Type == resource.TypeGroup {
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
// and parent that take them. A child folder that u ungroups does not move. The channels
// that go to one folder move together, so a move never deletes a free index that the
// ungroup moves, as the plan lists.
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
			func(t *group.Key) bool { return sameGroup(t, to) },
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
