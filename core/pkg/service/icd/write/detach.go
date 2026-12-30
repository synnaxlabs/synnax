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
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/x/set"
)

// detach removes from wm, which sends a message of ic, each binding of a field or an
// HTTP parameter that the message lacks. It leaves wm as it is when ic lacks the
// message, and a binding that names no field, for the checks to report. detach reports
// whether it changed wm.
func detach(ic icd.ICD, wm *icd.WriteMessage) bool {
	msg, ok := ic.Message(wm.Message)
	if !ok {
		return false
	}
	fields := set.New(lo.Map(
		msg.Payload.FieldBases(),
		func(b icd.BaseField, _ int) icd.FieldKey { return b.Key },
	)...)
	for key := range parametersOf(msg) {
		fields.Add(key)
	}
	held := func(b icd.WriteBinding, _ int) bool {
		f := b.Base().Field
		return f == uuid.Nil() || fields.Contains(f)
	}
	bound := lo.Filter(wm.Bindings, held)
	disabled := lo.Filter(wm.DisabledBindings, held)
	if len(bound) == len(wm.Bindings) && len(disabled) == len(wm.DisabledBindings) {
		return false
	}
	wm.Bindings, wm.DisabledBindings = bound, disabled
	return true
}

// DetachEach detaches the message of each of items from its ICD, read through snap, as
// detach does. of returns the ICD and the message of an item, and false for an item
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
	icds, err := r.icds.NewRetrieve().
		Where(icd.MatchKeys(lo.Uniq(keys)...)).
		SkipMissingKeys().
		ByKey(ctx, snap)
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
		if detach(ic, &wm) {
			changed = true
			items[i] = with(item, wm)
		}
	}
	return changed, nil
}
