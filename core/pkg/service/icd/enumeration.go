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
	"strconv"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
)

// linkedField is a JSON field that links an enumeration.
type linkedField struct {
	// path is the path in its ICD to the key of the enumeration that the field links.
	path   []string
	states States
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
				path = append(path, strconv.Itoa(j), "states", "enumeration")
				out = append(out, linkedField{path: path, states: *st})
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
		Entries: func(ic *ICD, target enumeration.Key) []string {
			var entries []string
			for _, f := range linkedFields(*ic) {
				if f.states.Enumeration != target {
					continue
				}
				for _, w := range f.states.Words {
					entries = append(entries, w.Entry)
				}
			}
			return entries
		},
		Locate: func(ic *ICD, target enumeration.Key) []string {
			for _, f := range linkedFields(*ic) {
				if f.states.Enumeration == target {
					return f.path
				}
			}
			return nil
		},
	})
}
