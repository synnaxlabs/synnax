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

	"github.com/synnaxlabs/gorp/migrate"
	v3 "github.com/synnaxlabs/synnax/pkg/service/panel/versions/v3"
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
		v3.StripTabs(&p.Root, showsRangeAlias)
		return p, nil
	},
)

func showsRangeAlias(t Tab) bool {
	r, ok := t.Variant.(ResourceTab)
	return ok && r.Resource.Type == rangeAliasType
}
