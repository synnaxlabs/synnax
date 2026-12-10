// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v3

import (
	"context"
	"slices"

	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	status "github.com/synnaxlabs/synnax/pkg/service/status/versions/v2"
)

// rangeAliasType is the resource type of a range alias, which the Core no longer
// stores.
const rangeAliasType resource.Type = "range-alias"

// RangeAliasMigration removes the range aliases from the owners that each stored status
// view filters by. A where whose owners held only range aliases still matches no
// status.
var RangeAliasMigration = migrate.NewEntry(
	"v63_drop_range_alias_view_owners",
	func(_ context.Context, v View) (View, error) {
		if s, ok := v.Variant.(StatusView); ok && s.Where != nil {
			stripRangeAliasOwners(s.Where)
			v.Variant = s
		}
		return v, nil
	},
)

func stripRangeAliasOwners(w *status.Where) {
	for i := range w.And {
		stripRangeAliasOwners(&w.And[i])
	}
	for i := range w.Or {
		stripRangeAliasOwners(&w.Or[i])
	}
	if w.Not != nil {
		stripRangeAliasOwners(w.Not)
	}
	n := len(w.Owners)
	w.Owners = slices.DeleteFunc(w.Owners, func(id resource.ID) bool {
		return id.Type == rangeAliasType
	})
	if n > 0 && len(w.Owners) == 0 {
		// An empty owners list encodes as an absent one, which matches every status.
		// The negation of an empty where matches none.
		w.Owners = nil
		w.And = append(w.And, status.Where{Not: &status.Where{}})
	}
}
