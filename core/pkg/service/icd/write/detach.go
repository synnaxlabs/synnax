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

// DetachEach detaches the message of each of items from its ICD, read through snap, as
// Detach does, and removes each item whose message Detach does not keep. of returns the
// ICD and the message of an item, and false for an item that sends no ICD message. with
// returns an item with the given message. DetachEach skips an item whose ICD does not
// exist, and reports whether it changed items.
func DetachEach[T any](
	ctx context.Context,
	snap gorp.Snapshot,
	r Resolver,
	items *[]T,
	of func(T) (icd.Key, icd.WriteMessage, bool),
	with func(T, icd.WriteMessage) T,
) (bool, error) {
	var keys []icd.Key
	for _, item := range *items {
		if key, _, ok := of(item); ok {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		return false, nil
	}
	icds, err := r.ICDs(ctx, snap, keys)
	if err != nil {
		return false, err
	}
	changed := false
	kept := make([]T, 0, len(*items))
	for _, item := range *items {
		key, wm, ok := of(item)
		ic, found := icds[key]
		if !ok || !found {
			kept = append(kept, item)
			continue
		}
		keep, detached := Detach(ic, &wm)
		if !detached {
			kept = append(kept, item)
			continue
		}
		changed = true
		if keep {
			kept = append(kept, with(item, wm))
		}
	}
	if changed {
		*items = kept
	}
	return changed, nil
}

// DetachTargets detaches the message of each of targets as DetachEach does.
func (r Resolver) DetachTargets(
	ctx context.Context,
	snap gorp.Snapshot,
	targets *[]icd.WriteTarget,
) (bool, error) {
	return DetachEach(
		ctx,
		snap,
		r,
		targets,
		func(t icd.WriteTarget) (icd.Key, icd.WriteMessage, bool) {
			return t.ICD, t.Message, true
		},
		func(t icd.WriteTarget, wm icd.WriteMessage) icd.WriteTarget {
			t.Message = wm
			return t
		},
	)
}
