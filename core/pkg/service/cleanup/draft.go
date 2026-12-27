// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cleanup

import (
	"context"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/x/validate"
)

// Draft returns r as a save would store it now, and stores nothing. r takes the place
// of the rule that its target has: it gets the key of that rule, and also its start
// when r keeps no data for less time. The key is zero when the target has no rule.
// Draft
// returns the validation errors of Writer.Create, except for a target that has a rule,
// and a path error that wraps query.ErrNotFound when the target does not exist.
func (s *Service) Draft(
	ctx context.Context,
	snap gorp.Snapshot,
	r Rule,
) (Rule, error) {
	if err := check(ctx, snap, r); err != nil {
		return Rule{}, err
	}
	if _, err := targetName(ctx, snap, r.Target); err != nil {
		return Rule{}, validate.PathedError(err, "target")
	}
	of := MatchHasTarget(false)
	if r.Target != nil {
		of = MatchTargets(*r.Target)
	}
	var stored []Rule
	if err := s.NewRetrieve().Where(of).Entries(&stored).Exec(ctx, snap); err != nil {
		return Rule{}, err
	}
	r.Key, r.Starts = Key{}, startFrom(s.clock)
	if len(stored) == 0 {
		return r, nil
	}
	r.Key = stored[0].Key
	if !shortens(stored[0], r) {
		r.Starts = stored[0].Starts
	}
	return r, nil
}
