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
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
)

// statesIn returns the states of each JSON field of ic that links an enumeration, in
// message and field order.
func statesIn(ic ICD) []States {
	var out []States
	for _, m := range ic.Messages {
		jp, ok := m.Payload.Variant.(JSONPayload)
		if !ok {
			continue
		}
		for _, f := range jp.Fields {
			if st := statesOf(f); st != nil {
				out = append(out, *st)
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
			keys := lo.Map(statesIn(*ic), func(st States, _ int) enumeration.Key {
				return st.Enumeration
			})
			return lo.Uniq(keys)
		},
		Entries: func(ic *ICD, target enumeration.Key) []string {
			var entries []string
			for _, st := range statesIn(*ic) {
				if st.Enumeration != target {
					continue
				}
				for _, w := range st.Words {
					entries = append(entries, w.Entry)
				}
			}
			return entries
		},
	})
}
