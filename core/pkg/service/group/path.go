// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package group

import (
	"context"
	"slices"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/set"
)

// Path is the chain of groups from the top down to a group.
type Path []Group

// Project returns the key of the project whose top holds the first group of p, or zero
// when that group sits anywhere else.
func (p Path) Project() uuid.UUID {
	if len(p) == 0 {
		return uuid.Nil()
	}
	place, _ := siblingOf(p[0])
	return place.Project
}

// Paths returns the path of each group with keys, as seen by snap. A path stops at a
// group whose parent is not a group, and at a group that it already holds, since a
// v0.62 Core stored a parent with no cycle check: the path of a group in a cycle starts
// at the group of the cycle just above it. It reads the groups one level at a time, and
// returns query.ErrNotFound when a group does not exist.
func Paths(ctx context.Context, snap gorp.Snapshot, keys ...Key) (map[Key]Path, error) {
	groups, parents, err := chain(ctx, snap, keys)
	if err != nil {
		return nil, err
	}
	paths := make(map[Key]Path, len(keys))
	for _, k := range keys {
		var (
			p      Path
			passed = make(set.Set[Key])
		)
		for at, ok := k, true; ok && !passed.Contains(at); at, ok = parents[at] {
			passed.Add(at)
			p = append(p, groups[at])
		}
		slices.Reverse(p)
		paths[k] = p
	}
	return paths, nil
}

// chain returns the groups with keys and every group above them, and the parent of each
// of those groups whose parent is a group, as seen by snap. It reads one level of
// groups at a time.
func chain(
	ctx context.Context,
	snap gorp.Snapshot,
	keys []Key,
) (map[Key]Group, map[Key]Key, error) {
	var (
		groups  = make(map[Key]Group, len(keys))
		parents = make(map[Key]Key, len(keys))
		level   = keys
	)
	for len(level) > 0 {
		var read []Group
		if err := gorp.BindValues(gorp.NewRetrieve[Key, *Group]().
			Where(gorp.MatchKeys[Key, *Group](level...)), &read).
			Exec(ctx, snap); err != nil {
			return nil, nil, err
		}
		for _, g := range read {
			groups[g.Key] = g
		}
		next := make(set.Set[Key])
		for _, g := range read {
			if g.Parent == nil || g.Parent.Type != resource.TypeGroup {
				continue
			}
			parent, err := KeyFromResourceID(*g.Parent)
			if err != nil {
				return nil, nil, err
			}
			parents[g.Key] = parent
			if _, seen := groups[parent]; !seen {
				next.Add(parent)
			}
		}
		level = next.Slice()
	}
	return groups, parents, nil
}

// Within returns the keys of the groups with keys and of every group under them, as
// seen by snap. A key with no group is left out. A group that allowed refuses is left
// out, and the walk does not go below it, even to a group that allowed accepts. A nil
// allowed accepts every group. It reads one level of groups at a time through the index
// of parents and takes each group once, so a stored chain of parents that comes back to
// a group it passed ends the walk.
func (s *Service) Within(
	ctx context.Context,
	snap gorp.Snapshot,
	allowed func(resource.ID) bool,
	keys ...Key,
) ([]Key, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	var level []Group
	if err := s.NewRetrieve().
		Where(MatchKeys(keys...)).
		SkipMissingKeys().
		Entries(&level).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	var (
		seen = make(set.Set[Key], len(level))
		out  = make([]Key, 0, len(level))
	)
	for len(level) > 0 {
		parents := make([]resource.ID, 0, len(level))
		for _, g := range level {
			if seen.Contains(g.Key) {
				continue
			}
			seen.Add(g.Key)
			id := g.ResourceID()
			if allowed != nil && !allowed(id) {
				continue
			}
			out = append(out, g.Key)
			parents = append(parents, id)
		}
		if len(parents) == 0 {
			break
		}
		var next []Group
		if err := s.NewRetrieve().
			Where(MatchParents(parents...)).
			Entries(&next).
			Exec(ctx, snap); err != nil {
			return nil, err
		}
		level = next
	}
	return out, nil
}
