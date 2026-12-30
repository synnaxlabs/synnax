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
	"fmt"
	"slices"
	"strconv"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// detach returns msgs, which read messages of ic, without each binding, enabled or
// disabled, or time field of a field that its message lacks. It leaves a read of a
// message that ic lacks, and a binding or time field that names no field, for the
// checks to report. detach reports whether it changed msgs.
func detach(ic icd.ICD, msgs []icd.ReadMessage) ([]icd.ReadMessage, bool) {
	changed := false
	out := slices.Clone(msgs)
	for j, rm := range out {
		msg, ok := ic.Message(rm.Message)
		if !ok {
			continue
		}
		fields := set.New(lo.Map(
			msg.Payload.FieldBases(),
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
		disabled := lo.Filter(rm.DisabledBindings, func(b icd.ReadBinding, _ int) bool {
			return held(b.Field)
		})
		if len(disabled) < len(rm.DisabledBindings) {
			changed = true
			out[j].DisabledBindings = disabled
		}
		if rm.Time != nil && !held(*rm.Time) {
			changed = true
			out[j].Time = nil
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

// CheckStart returns a validation error, at its path, when a task cannot start with
// reads because one of their messages reads no fields. It reads each ICD through snap,
// and skips a read of an ICD or a message that does not exist, which the check of the
// read reports.
func (r Resolver) CheckStart(
	ctx context.Context,
	snap gorp.Snapshot,
	reads []Read,
) error {
	return r.eachMessage(ctx, snap, reads,
		func(rm icd.ReadMessage) bool { return len(rm.Bindings) == 0 },
		func(rd Read, i int, msg icd.Message) error {
			return validate.PathedError(
				unbound(msg),
				slices.Concat(rd.Path, []string{"messages", strconv.Itoa(i)})...,
			)
		},
	)
}

// CheckUnits returns a validation error that names the field when a field of reads has
// another unit than the scale of its binding takes. It reads each ICD and scale through
// snap, and skips what CheckStart skips.
func (r Resolver) CheckUnits(
	ctx context.Context,
	snap gorp.Snapshot,
	reads []Read,
) error {
	var scaled []scale.Use
	if err := r.eachMessage(ctx, snap, reads,
		func(rm icd.ReadMessage) bool {
			return slices.ContainsFunc(rm.Bindings, func(b icd.ReadBinding) bool {
				return b.Scale != nil
			})
		},
		func(rd Read, i int, msg icd.Message) error {
			scaled = append(scaled, scaledInputs(msg, rd.Messages[i].Bindings)...)
			return nil
		},
	); err != nil {
		return err
	}
	return r.icds.Scales().CheckUnits(ctx, snap, scaled)
}

// eachMessage calls visit with each message of reads that matches, at its position in
// its read, until visit returns an error. It reads the ICDs through snap, and skips a
// message that does not exist.
func (r Resolver) eachMessage(
	ctx context.Context,
	snap gorp.Snapshot,
	reads []Read,
	matches func(icd.ReadMessage) bool,
	visit func(rd Read, i int, msg icd.Message) error,
) error {
	keys := lo.FilterMap(reads, func(rd Read, _ int) (icd.Key, bool) {
		return rd.ICD, slices.ContainsFunc(rd.Messages, matches)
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
		for i, rm := range rd.Messages {
			msg, ok := ic.Message(rm.Message)
			if !ok || !matches(rm) {
				continue
			}
			if err = visit(rd, i, msg); err != nil {
				return err
			}
		}
	}
	return nil
}

// scaledInputs returns the fields of msg that bindings bind with a scale.
func scaledInputs(msg icd.Message, bindings []icd.ReadBinding) []scale.Use {
	var inputs []scale.Use
	fields := fieldsOf(msg.Payload)
	for _, b := range bindings {
		if f, ok := fields[b.Field]; ok && b.Scale != nil {
			inputs = append(inputs, scale.Use{
				Name:  fmt.Sprintf("field %s of message %q", f.name, msg.Name),
				Unit:  f.unit,
				Scale: *b.Scale,
			})
		}
	}
	return inputs
}

// unbound returns the validation error of a read of msg that binds no fields. It names
// msg, and says whether msg has no fields or the read reads none of them.
func unbound(msg icd.Message) error {
	if len(fieldsOf(msg.Payload)) == 0 {
		return validate.Errorf("message %q has no fields", msg.Name)
	}
	return validate.Errorf("the task reads no fields of message %q", msg.Name)
}
