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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/set"
)

// MatchNested returns a filter for groups that sit in a parent when nested is true, and
// for top groups when nested is false.
func MatchNested(nested bool) Filter { return MatchHasParent(nested) }

// MatchAncestorsOf returns a filter for every group above any of the groups with keys
// that is not one of them. The chain stops at a parent that is not a group. A key with
// no group adds nothing.
func MatchAncestorsOf(keys ...Key) Filter {
	return func(Retrieve) gorp.Filter[Key, *Group] {
		return gorp.MatchKeysFunc[Key, *Group](func(ctx gorp.Context) ([]Key, error) {
			return ancestors(ctx, keys)
		})
	}
}

func ancestors(ctx gorp.Context, keys []Key) ([]Key, error) {
	var (
		out     []Key
		next    = keys
		visited = set.New(keys...)
	)
	for len(next) > 0 {
		var level []Group
		if err := gorp.BindValues(gorp.NewRetrieve[Key, *Group]().
			Where(gorp.MatchKeys[Key, *Group](next...)).
			SkipMissingKeys(), &level).
			Exec(ctx, ctx.Snapshot); err != nil {
			return nil, err
		}
		next = nil
		for _, g := range level {
			if g.Parent == nil || g.Parent.Type != resource.TypeGroup {
				continue
			}
			key, err := KeyFromResourceID(*g.Parent)
			if err != nil {
				return nil, err
			}
			if !visited.Contains(key) {
				visited.Add(key)
				next = append(next, key)
				out = append(out, key)
			}
		}
	}
	return out, nil
}
