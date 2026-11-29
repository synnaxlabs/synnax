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
	"strconv"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// Detach returns msgs, which read messages of ic, without each binding or index of a
// field that its message lacks. It leaves a read of a message that ic lacks as it is,
// for the check to report. Detach reports whether it changed msgs.
func Detach(ic icd.ICD, msgs []icd.ReadMessage) ([]icd.ReadMessage, bool) {
	changed := false
	out := slices.Clone(msgs)
	for j, rm := range out {
		i := slices.IndexFunc(ic.Messages, func(m icd.Message) bool {
			return m.Key == rm.Message
		})
		if i < 0 {
			continue
		}
		fields := set.New(lo.Map(
			ic.Messages[i].Payload.FieldBases(),
			func(b icd.BaseField, _ int) icd.FieldKey { return b.Key },
		)...)
		bound := lo.Filter(rm.Bindings, func(b icd.ReadBinding, _ int) bool {
			return fields.Contains(b.Field)
		})
		if len(bound) < len(rm.Bindings) {
			changed = true
			out[j].Bindings = bound
		}
		if rm.Index != nil {
			if !fields.Contains(*rm.Index) {
				changed = true
				out[j].Index = nil
			}
		}
	}
	if !changed {
		return msgs, false
	}
	return out, true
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
// reads no ICD. with returns an item with the given reads. DetachEach skips an item
// whose ICD does not exist, and reports whether it changed items.
func DetachEach[T any](
	ctx context.Context,
	snap gorp.Snapshot,
	r Resolver,
	items []T,
	of func(T) (icd.Key, []icd.ReadMessage, bool),
	with func(T, []icd.ReadMessage) T,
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
		key, msgs, ok := of(item)
		ic, found := icds[key]
		if !ok || !found {
			continue
		}
		if detached, did := Detach(ic, msgs); did {
			changed = true
			items[i] = with(item, detached)
		}
	}
	return changed, nil
}

// DetachEntries detaches the reads of each of entries as DetachEach does.
func (r Resolver) DetachEntries(
	ctx context.Context,
	snap gorp.Snapshot,
	entries []icd.ReadEntry,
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

// CheckBound returns a validation error at the path of the first message of reads that
// binds no fields, since a task cannot start with one.
func CheckBound(reads []Read) error {
	for _, rd := range reads {
		for j, rm := range rd.Messages {
			if len(rm.Bindings) == 0 {
				return validate.PathedError(
					validate.Errorf("binds no fields"),
					slices.Concat(rd.Path, []string{"messages", strconv.Itoa(j)})...,
				)
			}
		}
	}
	return nil
}
