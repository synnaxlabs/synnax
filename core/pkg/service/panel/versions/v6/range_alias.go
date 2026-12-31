// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v6

import (
	"context"
	"slices"

	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

// rangeAliasType is the resource type of a range alias, which the Core no longer
// stores.
const rangeAliasType resource.Type = "range-alias"

// RangeAliasTabsMigration removes each tab that shows a range alias from the stored
// panels.
var RangeAliasTabsMigration = migrate.NewEntry(
	"v63_strip_range_alias_tabs",
	func(_ context.Context, p Panel) (Panel, error) {
		StripTabs(&p.Root, showsRangeAlias)
		return p, nil
	},
)

func showsRangeAlias(t Tab) bool {
	r, ok := t.Variant.(ResourceTab)
	return ok && r.Resource.Type == rangeAliasType
}

// StripTabs removes each tab under n that drop matches, reporting whether anything
// changed. Emptied leaves stay in place: the schema allows them.
func StripTabs(n *Node, drop func(Tab) bool) bool {
	switch v := n.Variant.(type) {
	case SplitNode:
		first := StripTabs(&v.First, drop)
		last := StripTabs(&v.Last, drop)
		if !first && !last {
			return false
		}
		n.Variant = v
		return true
	case LeafNode:
		tabs := slices.DeleteFunc(slices.Clone(v.Tabs), drop)
		if len(tabs) == len(v.Tabs) {
			return false
		}
		v.Tabs = tabs
		n.Variant = v
		return true
	}
	return false
}
