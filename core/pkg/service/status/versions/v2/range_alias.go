// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v2

import (
	"context"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"go.uber.org/zap"
)

// rangeAliasType is the resource type of a range alias, which the Core no longer
// stores.
const rangeAliasType resource.Type = "range-alias"

// RangeAliasMigration deletes each stored status that a range alias owns, and logs
// each one it deletes.
var RangeAliasMigration = migrate.New(
	"v63_drop_range_alias_statuses",
	func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
		var statuses []stored
		if err := gorp.BindValues(gorp.NewRetrieve[Key, *stored]().
			Where(gorp.Match[Key](func(_ gorp.Context, s *stored) (bool, error) {
				return s.Owner != nil && s.Owner.Type == rangeAliasType, nil
			})), &statuses).
			Exec(ctx, tx); err != nil {
			return err
		}
		keys := make([]Key, len(statuses))
		for i, s := range statuses {
			keys[i] = s.Key
			ins.L.Info(
				"deleting a status that a range alias owns",
				zap.String("key", s.Key),
				zap.Stringer("owner", s.Owner),
			)
		}
		return gorp.WrapWriter[Key, *stored](tx).Delete(ctx, keys...)
	},
)
