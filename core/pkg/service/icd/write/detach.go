// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package write

import (
	"context"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
)

// Detach removes from wm, which sends a message of ic, each binding of a field that the
// message lacks. It returns false for kept when ic lacks the message, or when wm loses
// its last channel binding and so sends nothing. It reports whether it changed wm.
func Detach(ic icd.ICD, wm *icd.WriteMessage) (kept, changed bool) {
	i := slices.IndexFunc(ic.Messages, func(m icd.Message) bool {
		return m.Key == wm.Message
	})
	if i < 0 {
		return false, true
	}
	fields := lo.SliceToMap(
		ic.Messages[i].Payload.FieldBases(),
		func(b icd.BaseField) (icd.FieldKey, struct{}) { return b.Key, struct{}{} },
	)
	bound := lo.Filter(wm.Bindings, func(b icd.WriteBinding, _ int) bool {
		_, ok := fields[b.Base().Field]
		return ok
	})
	if len(bound) == len(wm.Bindings) {
		return true, false
	}
	wm.Bindings = bound
	return len(ChannelBindings(*wm)) > 0, true
}

// ICDs returns each ICD of keys that exists, read through snap.
func (r Resolver) ICDs(
	ctx context.Context,
	snap gorp.Snapshot,
	keys []icd.Key,
) (map[icd.Key]icd.ICD, error) {
	return r.icds.NewRetrieve().
		Where(icd.MatchKeys(lo.Uniq(keys)...)).
		SkipMissingKeys().
		ByKey(ctx, snap)
}

// DetachTargets detaches the message of each of targets from its ICD, read through
// snap, as Detach does, and removes each target that Detach does not keep.
// DetachTargets skips a target whose ICD does not exist, and reports whether it changed
// targets.
func (r Resolver) DetachTargets(
	ctx context.Context,
	snap gorp.Snapshot,
	targets *[]icd.WriteTarget,
) (bool, error) {
	icds, err := r.ICDs(
		ctx,
		snap,
		lo.Map(*targets, func(t icd.WriteTarget, _ int) icd.Key { return t.ICD }),
	)
	if err != nil {
		return false, err
	}
	changed := false
	kept := make([]icd.WriteTarget, 0, len(*targets))
	for _, t := range *targets {
		ic, ok := icds[t.ICD]
		if !ok {
			kept = append(kept, t)
			continue
		}
		keep, detached := Detach(ic, &t.Message)
		changed = changed || detached
		if keep {
			kept = append(kept, t)
		}
	}
	if changed {
		*targets = kept
	}
	return changed, nil
}
