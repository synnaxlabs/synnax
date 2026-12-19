// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package config

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/x/telem"
)

// boundRatesMigration returns a migration that lowers each rate above telem.MaxRate in
// a stored entry to telem.MaxRate, which an older Core may have stored before the rule.
// rates returns the rate fields of an entry.
func boundRatesMigration[T any, E entry[T]](
	rates func(E) []*telem.Rate,
) gorp.Migration {
	return migrate.New(
		"v64_bound_rates",
		func(ctx context.Context, tx gorp.Tx, _ alamos.Instrumentation) error {
			var entries []E
			if err := gorp.NewRetrieve[uuid.UUID, E]().
				Entries(&entries).
				Exec(ctx, tx); err != nil {
				return err
			}
			bounded := make([]E, 0, len(entries))
			for _, e := range entries {
				if boundRates(rates(e)) {
					bounded = append(bounded, e)
				}
			}
			if len(bounded) == 0 {
				return nil
			}
			return gorp.WrapWriter[uuid.UUID, E](tx).Set(ctx, bounded...)
		},
	)
}

// upgradeRates returns an UpgradeEntry that lowers each rate above telem.MaxRate in an
// entry to telem.MaxRate, then runs upgrade when it is not nil.
func upgradeRates[T any, E entry[T]](
	rates func(E) []*telem.Rate,
	upgrade func(E),
) func(E) {
	return func(e E) {
		boundRates(rates(e))
		if upgrade != nil {
			upgrade(e)
		}
	}
}

// boundRates lowers each rate above telem.MaxRate to telem.MaxRate. It reports whether
// it changed a rate.
func boundRates(rates []*telem.Rate) bool {
	changed := false
	for _, r := range rates {
		if *r > telem.MaxRate {
			*r, changed = telem.MaxRate, true
		}
	}
	return changed
}
