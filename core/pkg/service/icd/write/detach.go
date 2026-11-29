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
	"github.com/synnaxlabs/x/set"
)

// Detach removes from wm, which sends a message of ic, each binding of a field that the
// message lacks. It leaves wm as it is when ic lacks the message, for the check to
// report. Detach reports whether it changed wm.
func Detach(ic icd.ICD, wm *icd.WriteMessage) bool {
	i := slices.IndexFunc(ic.Messages, func(m icd.Message) bool {
		return m.Key == wm.Message
	})
	if i < 0 {
		return false
	}
	fields := set.New(lo.Map(
		ic.Messages[i].Payload.FieldBases(),
		func(b icd.BaseField, _ int) icd.FieldKey { return b.Key },
	)...)
	bound := lo.Filter(wm.Bindings, func(b icd.WriteBinding, _ int) bool {
		return fields.Contains(b.Base().Field)
	})
	if len(bound) == len(wm.Bindings) {
		return false
	}
	wm.Bindings = bound
	return true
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
// Detach does. of returns the ICD and the message of an item, and false for an item
// that sends no ICD message. with returns an item with the given message. DetachEach
// skips an item whose ICD does not exist, and reports whether it changed items.
func DetachEach[T any](
	ctx context.Context,
	snap gorp.Snapshot,
	r Resolver,
	items []T,
	of func(T) (icd.Key, icd.WriteMessage, bool),
	with func(T, icd.WriteMessage) T,
) (bool, error) {
	var keys []icd.Key
	for _, item := range items {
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
	for i, item := range items {
		key, wm, ok := of(item)
		ic, found := icds[key]
		if !ok || !found {
			continue
		}
		wm.Bindings = slices.Clone(wm.Bindings)
		if Detach(ic, &wm) {
			changed = true
			items[i] = with(item, wm)
		}
	}
	return changed, nil
}

// DetachTargets detaches the message of each of targets as DetachEach does.
func (r Resolver) DetachTargets(
	ctx context.Context,
	snap gorp.Snapshot,
	targets []icd.WriteTarget,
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
