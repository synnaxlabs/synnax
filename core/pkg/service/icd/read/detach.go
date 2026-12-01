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

// detach returns msgs, which read messages of ic, without each binding or index of a
// field that its message lacks. It leaves a read of a message that ic lacks as it is,
// for the check to report. detach reports whether it changed msgs.
func detach(ic icd.ICD, msgs []icd.ReadMessage) ([]icd.ReadMessage, bool) {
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

// DetachEach detaches the reads of each of items from its ICD, read through snap, as
// detach does. of returns the ICD and the reads of an item, and false for an item that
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
	icds, err := r.icds.NewRetrieve().
		Where(icd.MatchKeys(lo.Uniq(keys)...)).
		SkipMissingKeys().
		ByKey(ctx, snap)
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
		if detached, did := detach(ic, msgs); did {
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
// binds no fields, since a task cannot start with one. It reads each ICD through snap,
// and skips a read of a JSON message with no fields, which only a deploy refuses, and a
// read of an ICD or a message that does not exist, which the check of the read reports.
func (r Resolver) CheckBound(
	ctx context.Context,
	snap gorp.Snapshot,
	reads []Read,
) error {
	keys := lo.FilterMap(reads, func(rd Read, _ int) (icd.Key, bool) {
		return rd.ICD, slices.ContainsFunc(rd.Messages, func(rm icd.ReadMessage) bool {
			return len(rm.Bindings) == 0
		})
	})
	if len(keys) == 0 {
		return nil
	}
	icds, err := r.icds.NewRetrieve().
		Where(icd.MatchKeys(lo.Uniq(keys)...)).
		SkipMissingKeys().
		ByKey(ctx, snap)
	if err != nil {
		return err
	}
	for _, rd := range reads {
		ic, ok := icds[rd.ICD]
		if !ok {
			continue
		}
		for j, rm := range rd.Messages {
			if len(rm.Bindings) > 0 || !fielded(ic, rm.Message) {
				continue
			}
			return validate.PathedError(
				validate.Errorf("binds no fields"),
				slices.Concat(rd.Path, []string{"messages", strconv.Itoa(j)})...,
			)
		}
	}
	return nil
}

// fielded reports whether ic holds the message with key m, and that message is not a
// JSON message with no fields.
func fielded(ic icd.ICD, m icd.MessageKey) bool {
	msg, ok := lo.Find(ic.Messages, func(msg icd.Message) bool { return msg.Key == m })
	if !ok {
		return false
	}
	jp, isJSON := msg.Payload.Variant.(icd.JSONPayload)
	return !isJSON || len(jp.Fields) > 0
}
