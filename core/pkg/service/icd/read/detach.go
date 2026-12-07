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
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// detach returns msgs, which read messages of ic, without each binding or index of a
// field that its message lacks. It leaves a read of a message that ic lacks, and a
// binding or index that names no field, for the checks to report. detach reports
// whether it changed msgs.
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
		held := func(f icd.FieldKey) bool { return f == uuid.Nil() || fields.Contains(f) }
		bound := lo.Filter(rm.Bindings, func(b icd.ReadBinding, _ int) bool {
			return held(b.Field)
		})
		if len(bound) < len(rm.Bindings) {
			changed = true
			out[j].Bindings = bound
		}
		if rm.Index != nil {
			if !held(*rm.Index) {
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

// CheckBound returns a validation error at the path of the first message of reads that
// reads no fields, since a task cannot start with one. It reads each ICD through snap,
// and skips a read of an ICD or a message that does not exist, which the check of the
// read reports.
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
			msg, ok := ic.Message(rm.Message)
			if !ok || len(rm.Bindings) > 0 {
				continue
			}
			return validate.PathedError(
				unbound(msg),
				slices.Concat(rd.Path, []string{"messages", strconv.Itoa(j)})...,
			)
		}
	}
	return nil
}

// unbound returns the validation error of a read of msg that binds no fields. It names
// msg, and says whether msg has no fields or the read reads none of them.
func unbound(msg icd.Message) error {
	if len(fieldsOf(msg.Payload)) == 0 {
		return validate.Errorf("message %q has no fields", msg.Name)
	}
	return validate.Errorf("the task reads no fields of message %q", msg.Name)
}
