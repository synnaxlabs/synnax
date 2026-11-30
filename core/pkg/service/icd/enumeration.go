// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package icd

import (
	"context"
	"slices"
	"strconv"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/x/set"
)

// linkedField is a JSON field that links an enumeration.
type linkedField struct {
	// indexPath is the path to the field's states in its ICD, by index.
	indexPath []string
	// keyPath is the path to the field's states in its ICD, by key, as actions take it.
	keyPath []string
	states  States
}

// linkedFields returns each JSON field of ic that links an enumeration, in message and
// field order.
func linkedFields(ic ICD) []linkedField {
	var out []linkedField
	for i, m := range ic.Messages {
		jp, ok := m.Payload.Variant.(JSONPayload)
		if !ok {
			continue
		}
		for j, f := range jp.Fields {
			if st := statesOf(f); st != nil {
				path := []string{"messages", strconv.Itoa(i), "payload", "fields"}
				keyPath := []string{"messages", m.Key.String(), "payload", "fields"}
				out = append(out, linkedField{
					indexPath: append(path, strconv.Itoa(j), "states"),
					keyPath:   append(keyPath, f.Base().Key.String(), "states"),
					states:    *st,
				})
			}
		}
	}
	return out
}

// statesOf returns the states of f, or nil when f links no enumeration.
func statesOf(f JSONField) *States {
	switch v := f.Variant.(type) {
	case FloatJSONField:
		return v.States
	case IntegerJSONField:
		return v.States
	case UnsignedJSONField:
		return v.States
	case BooleanJSONField:
		return v.States
	}
	return nil
}

// newEnumerationReference returns the reference from each ICD to the enumerations that
// its fields link. A word must name an entry of its field's enumeration.
func newEnumerationReference(
	enumerations *enumeration.Service,
) *gorp.KeyReference[Key, ICD, enumeration.Key] {
	return enumeration.NewReference(enumerations, enumeration.ReferenceConfig[Key, ICD]{
		Name: "enumeration",
		Targets: func(ic *ICD) []enumeration.Key {
			var keys []enumeration.Key
			for _, f := range linkedFields(*ic) {
				keys = append(keys, f.states.Enumeration)
			}
			return lo.Uniq(keys)
		},
		Entries: func(ic *ICD, target enumeration.Key) []enumeration.EntryRef {
			var refs []enumeration.EntryRef
			for _, f := range linkedFields(*ic) {
				if f.states.Enumeration != target {
					continue
				}
				for k, w := range f.states.Words {
					at := []string{"words", strconv.Itoa(k), "entry"}
					refs = append(refs, enumeration.EntryRef{
						Path: slices.Concat(f.indexPath, at),
						Key:  w.Entry,
					})
				}
			}
			return refs
		},
		Locate: func(ic *ICD, target enumeration.Key) []string {
			for _, f := range linkedFields(*ic) {
				if f.states.Enumeration == target {
					return slices.Concat(f.indexPath, []string{"enumeration"})
				}
			}
			return nil
		},
	})
}

// dropRemovedWords returns a hook that removes each word of ic whose entry its
// enumeration no longer has. It runs when an enumeration that ic links is set, so
// removing an entry removes the words that name it in the same transaction.
func (s *Service) dropRemovedWords(
	enumerations *enumeration.Service,
) func(context.Context, gorp.Tx, ICD) error {
	return func(ctx context.Context, tx gorp.Tx, ic ICD) error {
		entries := make(map[enumeration.Key]set.Set[string])
		var acts []Action
		for _, f := range linkedFields(ic) {
			keys, ok := entries[f.states.Enumeration]
			if !ok {
				var en enumeration.Enumeration
				if err := enumerations.NewRetrieve().
					Where(enumeration.MatchKeys(f.states.Enumeration)).
					Entry(&en).
					Exec(ctx, tx); err != nil {
					return err
				}
				keys = make(set.Set[string], len(en.Entries))
				for _, e := range en.Entries {
					keys.Add(e.Key)
				}
				entries[f.states.Enumeration] = keys
			}
			kept := lo.Filter(f.states.Words, func(w Word, _ int) bool {
				return keys.Contains(w.Entry)
			})
			if len(kept) == len(f.states.Words) {
				continue
			}
			acts = append(acts, NewSetAction(SetPayload{
				Path:  slices.Concat(f.keyPath, []string{"words"}),
				Value: kept,
			}))
		}
		if len(acts) == 0 {
			return nil
		}
		return s.NewWriter(tx).Apply(ctx, ic.Key, acts...)
	}
}
