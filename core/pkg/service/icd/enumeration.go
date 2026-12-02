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
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/validate"
)

// linkedField is a JSON field that links an enumeration.
type linkedField struct {
	// indexPath is the path to the field's states in its ICD, by index.
	indexPath []string
	// keyPath is the path to the field's states in its ICD, by key, as actions take it.
	keyPath []string
	// states points at the states of the field in its ICD.
	states *States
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
			if st := StatesOf(f); st != nil {
				out = append(out, linkedField{
					indexPath: []string{
						"messages",
						strconv.Itoa(i),
						"payload",
						"fields",
						strconv.Itoa(j),
						"states",
					},
					keyPath: []string{
						"messages", m.Key.String(), "payload", "fields",
						f.Base().Key.String(), "states",
					},
					states: st,
				})
			}
		}
	}
	return out
}

// linkedEnumerations returns the key of each enumeration that a field of ic links,
// once, in field order.
func linkedEnumerations(ic ICD) []enumeration.Key {
	fields := linkedFields(ic)
	keys := make([]enumeration.Key, 0, len(fields))
	for _, f := range fields {
		keys = append(keys, f.states.Enumeration)
	}
	return lo.Uniq(keys)
}

// StatesOf returns the states of f, or nil when f links no enumeration.
func StatesOf(f JSONField) *States {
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

// Worded reports whether f has words. The default of such a field is an entry value,
// which takes no scale or offset.
func Worded(f JSONField) bool {
	st := StatesOf(f)
	return st != nil && len(st.Words) > 0
}

// NumberDefault returns the default of f, a number or boolean field, as a number: 1 for
// true and 0 for false. ok is false when f has no default or is of another type.
func NumberDefault(f JSONField) (float64, bool) {
	switch v := f.Variant.(type) {
	case FloatJSONField:
		return numberOf(v.Default)
	case IntegerJSONField:
		return numberOf(v.Default)
	case UnsignedJSONField:
		return numberOf(v.Default)
	case BooleanJSONField:
		if v.Default != nil {
			return lo.Ternary(*v.Default, 1.0, 0.0), true
		}
	}
	return 0, false
}

func numberOf[N types.Numeric](d *N) (float64, bool) {
	if d == nil {
		return 0, false
	}
	return float64(*d), true
}

// WordValues returns the value of the entry of each word of st, in word order. It
// returns a validation error when enumerations lacks the enumeration of st, or the
// enumeration lacks the entry of a word.
func WordValues(
	st States,
	enumerations map[enumeration.Key]enumeration.Enumeration,
) ([]float64, error) {
	en, ok := enumerations[st.Enumeration]
	if !ok {
		return nil, errors.Wrapf(
			validate.ErrValidation, "enumeration %s does not exist", st.Enumeration,
		)
	}
	values := make(map[string]float64, len(en.Entries))
	for _, e := range en.Entries {
		values[e.Key] = e.Value
	}
	out := make([]float64, len(st.Words))
	for i, w := range st.Words {
		if out[i], ok = values[w.Entry]; !ok {
			return nil, errors.Wrapf(
				validate.ErrValidation,
				"enumeration %q has no entry %q",
				en.Name,
				w.Entry,
			)
		}
	}
	return out, nil
}

// Enumerations returns the enumerations that the JSON fields of ics link, by key, read
// through snap. An enumeration that does not exist is absent.
func (s *Service) Enumerations(
	ctx context.Context,
	snap gorp.Snapshot,
	ics ...ICD,
) (map[enumeration.Key]enumeration.Enumeration, error) {
	var keys []enumeration.Key
	for _, ic := range ics {
		for _, f := range linkedFields(ic) {
			keys = append(keys, f.states.Enumeration)
		}
	}
	if len(keys) == 0 {
		return nil, nil
	}
	var found []enumeration.Enumeration
	if err := s.enumerations.NewRetrieve().
		Where(enumeration.MatchKeys(lo.Uniq(keys)...)).
		SkipMissingKeys().
		Entries(&found).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	return lo.KeyBy(found, func(en enumeration.Enumeration) enumeration.Key {
		return en.Key
	}), nil
}

// hasEnumValues returns true when f maps text to values through enum_values.
func hasEnumValues(f JSONField) bool {
	switch v := f.Variant.(type) {
	case FloatJSONField:
		return len(v.EnumValues) > 0
	case IntegerJSONField:
		return len(v.EnumValues) > 0
	case UnsignedJSONField:
		return len(v.EnumValues) > 0
	case BooleanJSONField:
		return len(v.EnumValues) > 0
	}
	return false
}

// validateStates returns a path-scoped validation error for each JSON field of ic that
// sets both enum_values and states, as a read could not tell which one maps its text.
func validateStates(ic ICD) error {
	v := validate.New("icd")
	for i, m := range ic.Messages {
		jp, ok := m.Payload.Variant.(JSONPayload)
		if !ok {
			continue
		}
		fields := "messages." + strconv.Itoa(i) + ".payload.fields."
		for j, f := range jp.Fields {
			v.Ternary(
				fields+strconv.Itoa(j)+".states",
				StatesOf(f) != nil && hasEnumValues(f),
				"must not be set with enum_values",
			)
		}
	}
	return v.Error()
}

// newEnumerationReference returns the reference from each ICD to the enumerations that
// its fields link. A word must name an entry of its field's enumeration.
func newEnumerationReference(
	enumerations *enumeration.Service,
) *gorp.KeyReference[Key, ICD, enumeration.Key] {
	return enumeration.NewReference(enumerations, enumeration.ReferenceConfig[Key, ICD]{
		Name:    "enumeration",
		Targets: func(ic *ICD) []enumeration.Key { return linkedEnumerations(*ic) },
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
		Retarget: retargetFields(enumerations),
	})
}

// newEnumerationReader returns a function that reads the enumeration with a key in tx,
// once for each key.
func newEnumerationReader(
	ctx context.Context,
	tx gorp.Tx,
	enumerations *enumeration.Service,
) func(enumeration.Key) (enumeration.Enumeration, error) {
	read := make(map[enumeration.Key]enumeration.Enumeration)
	return func(key enumeration.Key) (enumeration.Enumeration, error) {
		if en, ok := read[key]; ok {
			return en, nil
		}
		var en enumeration.Enumeration
		if err := enumerations.NewRetrieve().
			Where(enumeration.MatchKeys(key)).
			Entry(&en).
			Exec(ctx, tx); err != nil {
			return en, err
		}
		read[key] = en
		return en, nil
	}
}

// retargetFields returns a function that moves each field of an ICD from an enumeration
// that to holds to the one that to maps it to, and remaps its words by entry value.
func retargetFields(
	enumerations *enumeration.Service,
) func(context.Context, gorp.Tx, *ICD, map[enumeration.Key]enumeration.Key) error {
	return func(
		ctx context.Context,
		tx gorp.Tx,
		ic *ICD,
		to map[enumeration.Key]enumeration.Key,
	) error {
		read := newEnumerationReader(ctx, tx, enumerations)
		for _, f := range linkedFields(*ic) {
			target, ok := to[f.states.Enumeration]
			if !ok {
				continue
			}
			from, err := read(f.states.Enumeration)
			if err != nil {
				return err
			}
			next, err := read(target)
			if err != nil {
				return err
			}
			f.states.Enumeration = target
			f.states.Words = remapWords(f.states.Words, from, next)
		}
		return nil
	}
}

// remapWords returns words with each entry of from renamed to the entry of to that has
// the same value. A word whose value to lacks is dropped.
func remapWords(words []Word, from, to enumeration.Enumeration) []Word {
	byValue := make(map[float64]string, len(to.Entries))
	for _, e := range to.Entries {
		byValue[e.Value] = e.Key
	}
	values := entryValues(from)
	return lo.FilterMap(words, func(w Word, _ int) (Word, bool) {
		value, ok := values[w.Entry]
		if !ok {
			return w, false
		}
		key, ok := byValue[value]
		return Word{Text: w.Text, Entry: key}, ok
	})
}

// entryValues returns the value of each entry of en by key.
func entryValues(en enumeration.Enumeration) map[string]float64 {
	values := make(map[string]float64, len(en.Entries))
	for _, e := range en.Entries {
		values[e.Key] = e.Value
	}
	return values
}

// dropRemovedWords returns a hook that removes each word of ic whose entry its
// enumeration no longer has. It runs when an enumeration that ic links is set, so
// removing an entry removes the words that name it in the same transaction.
func (s *Service) dropRemovedWords(
	enumerations *enumeration.Service,
) func(context.Context, gorp.Tx, ICD) error {
	return func(ctx context.Context, tx gorp.Tx, ic ICD) error {
		read := newEnumerationReader(ctx, tx, enumerations)
		var acts []Action
		for _, f := range linkedFields(ic) {
			en, err := read(f.states.Enumeration)
			if err != nil {
				return err
			}
			keys := enumeration.EntryKeys(en)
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
