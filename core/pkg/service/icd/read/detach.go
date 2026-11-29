// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package read

import (
	"context"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
)

// Detach returns msgs, which read messages of ic, without each read of a message that
// ic lacks, and without each binding or index of a field that its message lacks. A read
// that loses its last binding goes too, since it reads nothing. Detach reports whether
// it changed msgs.
func Detach(ic icd.ICD, msgs []icd.ReadMessage) ([]icd.ReadMessage, bool) {
	changed := false
	kept := make([]icd.ReadMessage, 0, len(msgs))
	for _, rm := range msgs {
		i := slices.IndexFunc(ic.Messages, func(m icd.Message) bool {
			return m.Key == rm.Message
		})
		if i < 0 {
			changed = true
			continue
		}
		fields := lo.SliceToMap(
			ic.Messages[i].Payload.FieldBases(),
			func(b icd.BaseField) (icd.FieldKey, struct{}) { return b.Key, struct{}{} },
		)
		bound := lo.Filter(rm.Bindings, func(b icd.ReadBinding, _ int) bool {
			_, ok := fields[b.Field]
			return ok
		})
		if len(bound) < len(rm.Bindings) {
			changed = true
			if len(bound) == 0 {
				continue
			}
			rm.Bindings = bound
		}
		if rm.Index != nil {
			if _, ok := fields[*rm.Index]; !ok {
				changed = true
				rm.Index = nil
			}
		}
		kept = append(kept, rm)
	}
	if !changed {
		return msgs, false
	}
	return kept, true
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

// DetachEach detaches the reads of each of items from its ICD, read through snap, as
// Detach does. of returns the ICD and the reads of an item, and false for an item that
// reads no ICD. with returns an item with the given reads. An item that loses its last
// read goes too. DetachEach skips an item whose ICD does not exist, and reports whether
// it changed items.
func DetachEach[T any](
	ctx context.Context,
	snap gorp.Snapshot,
	r Resolver,
	items *[]T,
	of func(T) (icd.Key, []icd.ReadMessage, bool),
	with func(T, []icd.ReadMessage) T,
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
		key, msgs, ok := of(item)
		ic, found := icds[key]
		if !ok || !found {
			kept = append(kept, item)
			continue
		}
		detached, did := Detach(ic, msgs)
		if !did {
			kept = append(kept, item)
			continue
		}
		changed = true
		if len(detached) > 0 {
			kept = append(kept, with(item, detached))
		}
	}
	if changed {
		*items = kept
	}
	return changed, nil
}

// DetachEntries detaches the reads of each of entries as DetachEach does.
func (r Resolver) DetachEntries(
	ctx context.Context,
	snap gorp.Snapshot,
	entries *[]icd.ReadEntry,
) (bool, error) {
	return DetachEach(
		ctx,
		snap,
		r,
		entries,
		func(e icd.ReadEntry) (icd.Key, []icd.ReadMessage, bool) {
			return e.ICD, e.Messages, true
		},
		func(e icd.ReadEntry, msgs []icd.ReadMessage) icd.ReadEntry {
			e.Messages = msgs
			return e
		},
	)
}
