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

// DetachEntries detaches the messages of each of entries from its ICD, read through
// snap, as Detach does. An entry that loses its last message goes too. DetachEntries
// skips an entry whose ICD does not exist, and reports whether it changed entries.
func (r Resolver) DetachEntries(
	ctx context.Context,
	snap gorp.Snapshot,
	entries *[]icd.ReadEntry,
) (bool, error) {
	icds, err := r.ICDs(
		ctx,
		snap,
		lo.Map(*entries, func(e icd.ReadEntry, _ int) icd.Key { return e.ICD }),
	)
	if err != nil {
		return false, err
	}
	changed := false
	kept := make([]icd.ReadEntry, 0, len(*entries))
	for _, e := range *entries {
		ic, ok := icds[e.ICD]
		if !ok {
			kept = append(kept, e)
			continue
		}
		msgs, detached := Detach(ic, e.Messages)
		if !detached {
			kept = append(kept, e)
			continue
		}
		changed = true
		if len(msgs) > 0 {
			e.Messages = msgs
			kept = append(kept, e)
		}
	}
	if changed {
		*entries = kept
	}
	return changed, nil
}
