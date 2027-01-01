// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package rack

import (
	"context"
	"strconv"

	"github.com/synnaxlabs/gorp"
)

// Of returns the rack that the record target holds a Place link to, and false when it
// holds none. It returns an error wrapping query.ErrNotFound when target does not
// exist.
func Of(ctx context.Context, tx gorp.Tx, target gorp.Target) (Key, bool, error) {
	links, err := gorp.LinksOf(ctx, tx, target)
	if err != nil {
		return 0, false, err
	}
	for _, l := range links {
		if l.Kind != gorp.Place || l.Target.Table != tableName {
			continue
		}
		k, err := strconv.ParseUint(l.Target.Key, 10, 32)
		if err != nil {
			return 0, false, err
		}
		return Key(k), true, nil
	}
	return 0, false, nil
}
