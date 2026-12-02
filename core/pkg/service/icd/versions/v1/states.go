// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	enumeration "github.com/synnaxlabs/synnax/pkg/service/enumeration/versions/v0"
	v0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	"github.com/synnaxlabs/x/errors"
	payload "github.com/synnaxlabs/x/payload/versions/v0"
	"github.com/synnaxlabs/x/set"
	"go.uber.org/zap"
)

// Intern returns an enumeration with name and entries. It creates one, or returns one
// that an earlier call made with equal entries.
type Intern func(
	ctx context.Context,
	name string,
	entries []enumeration.Entry,
) (enumeration.Enumeration, error)

// MigrationConfig is the configuration for NewMigration.
type MigrationConfig struct {
	// Intern opens the Intern of the migration's transaction.
	Intern func(gorp.Tx) Intern
}

// NewMigration returns the migration that lifts stored ICDs from v0 to v1 as MigrateICD
// does and logs each binary field that is not a number. Then InternStates gives the
// JSON number and boolean fields with enum values enumerations, and logs each change.
func NewMigration(cfg MigrationConfig) gorp.Migration {
	const key = "v63_message_cycle_time"
	return migrate.New(
		key,
		func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
			intern := cfg.Intern(tx)
			return migrate.NewInstrumentedEntry(
				key,
				func(
					ctx context.Context,
					old v0.ICD,
					ins alamos.Instrumentation,
				) (ICD, error) {
					ic, err := migrateStored(ctx, old, ins)
					if err != nil {
						return ICD{}, err
					}
					note := func(path, change string) {
						ins.L.Warn(
							"changed an ICD field to states",
							zap.Stringer("icd", old.Key),
							zap.String("field", path),
							zap.String("change", change),
						)
					}
					return ic, InternStates(ctx, &ic, old, nil, intern, note)
				},
			).Run(ctx, tx, ins)
		},
	)
}

// InternStates gives each JSON number and boolean field of ic whose field in old has
// enum values an enumeration through intern, named "<ICD name>: <field name>". ic must
// be old lifted by MigrateICD, which keeps each message and field at its index.
//
// Each value gets one entry, in the order of first use, named by its first label. Each
// label becomes a word of the entry of its value, and the field's enum values empty. A
// value that an entry cannot hold drops: a NaN or infinite float, or an integer past
// 2^53. A repeated label drops. A field with no entries gets no states. On a field with
// words and a scale or offset, the default becomes its scaled value, and drops when its
// type cannot hold that value. note receives the path of a field and each change. Field
// j of message i is at paths[i].fields.j, or at its path in ic when paths is nil.
func InternStates(
	ctx context.Context,
	ic *ICD,
	old v0.ICD,
	paths []string,
	intern Intern,
	note func(path, change string),
) error {
	if len(ic.Messages) != len(old.Messages) {
		return errors.Newf(
			"ICD has %d messages, but its v0 shape has %d",
			len(ic.Messages),
			len(old.Messages),
		)
	}
	for i, m := range old.Messages {
		oldPayload, ok := m.Payload.Variant.(v0.JSONPayload)
		if !ok {
			continue
		}
		p, ok := ic.Messages[i].Payload.Variant.(JSONPayload)
		if !ok || len(p.Fields) != len(oldPayload.Fields) {
			return errors.Newf("message %s differs from its v0 shape", m.Key)
		}
		at := "messages." + strconv.Itoa(i) + ".payload"
		if paths != nil {
			at = paths[i]
		}
		for j, f := range oldPayload.Fields {
			path := at + ".fields." + strconv.Itoa(j)
			if err := internField(
				ctx,
				&p.Fields[j],
				f,
				ic.Name,
				intern,
				func(change string) { note(path, change) },
			); err != nil {
				return errors.Wrapf(err, "ICD %s field %s", ic.Key, f.Base().Key)
			}
		}
		ic.Messages[i].Payload.Variant = p
	}
	return nil
}

// label is an enum value of a v0 field as an entry value. drop says why an entry cannot
// hold the value, or is empty.
type label struct {
	text  string
	value float64
	drop  string
}

// labelsOf returns the enum values of old as labels, with true as 1 and false as 0, or
// nil when old is not a number or boolean field.
func labelsOf(old v0.JSONField) []label {
	switch v := old.Variant.(type) {
	case v0.FloatJSONField:
		return lo.Map(v.EnumValues, func(e payload.FloatEntry, _ int) label {
			l := label{text: e.Label, value: float64(e.Value)}
			if math.IsNaN(l.value) || math.IsInf(l.value, 0) {
				l.drop = fmt.Sprintf("its value %v is not finite", l.value)
			}
			return l
		})
	case v0.IntegerJSONField:
		return lo.Map(v.EnumValues, func(e payload.IntegerEntry, _ int) label {
			l := label{text: e.Label, value: float64(e.Value)}
			if e.Value > 1<<53 || e.Value < -(1<<53) {
				l.drop = fmt.Sprintf("its value %d is past 2^53", e.Value)
			}
			return l
		})
	case v0.UnsignedJSONField:
		return lo.Map(v.EnumValues, func(e payload.UnsignedEntry, _ int) label {
			l := label{text: e.Label, value: float64(e.Value)}
			if e.Value > 1<<53 {
				l.drop = fmt.Sprintf("its value %d is past 2^53", e.Value)
			}
			return l
		})
	case v0.BooleanJSONField:
		return lo.Map(v.EnumValues, func(e payload.BooleanEntry, _ int) label {
			return label{text: e.Label, value: lo.Ternary(e.Value, 1.0, 0.0)}
		})
	}
	return nil
}

// internField gives f, old lifted to v1, the states of the enum values of old, as
// InternStates does. note receives each change.
func internField(
	ctx context.Context,
	f *JSONField,
	old v0.JSONField,
	icdName string,
	intern Intern,
	note func(change string),
) error {
	labels := labelsOf(old)
	if len(labels) == 0 {
		return nil
	}
	if f.Type() != old.Type() {
		return errors.Newf("field is %s, but its v0 shape is %s", f.Type(), old.Type())
	}
	entries, kept := entriesOf(labels, note)
	var st *States
	if len(entries) > 0 {
		en, err := intern(ctx, icdName+": "+f.Base().Name, entries)
		if err != nil {
			return err
		}
		keys := make(map[float64]string, len(en.Entries))
		for _, e := range en.Entries {
			keys[e.Value] = e.Key
		}
		st = &States{
			Enumeration: en.Key,
			Words: lo.Map(kept, func(l label, _ int) Word {
				return Word{Text: l.text, Entry: keys[l.value]}
			}),
		}
	}
	f.Variant = withStates(f.Variant, st, note)
	return nil
}

// entriesOf returns one entry for each distinct value of labels, in order of first
// use, and the labels that stay as words. note receives each dropped label.
func entriesOf(
	labels []label,
	note func(change string),
) ([]enumeration.Entry, []label) {
	var (
		entries []enumeration.Entry
		kept    []label
		texts   = make(set.Set[string], len(labels))
		values  = make(set.Set[float64], len(labels))
	)
	for _, l := range labels {
		if texts.Contains(l.text) {
			note(fmt.Sprintf(
				"enum label %q was dropped: it repeats an earlier label",
				l.text,
			))
			continue
		}
		texts.Add(l.text)
		if l.drop != "" {
			note(fmt.Sprintf("enum label %q was dropped: %s", l.text, l.drop))
			continue
		}
		kept = append(kept, l)
		if !values.Contains(l.value) {
			values.Add(l.value)
			entries = append(entries, enumeration.Entry{
				Key:   uuid.New().String(),
				Value: l.value,
				Name:  l.text,
			})
		}
	}
	return entries, kept
}

// withStates returns v, a number or boolean field, with st and no enum values. When st
// is not nil and v scales, its default becomes the scaled value, or drops when v cannot
// hold that value. note receives the drop.
func withStates(
	v JSONFieldVariant,
	st *States,
	note func(change string),
) JSONFieldVariant {
	switch f := v.(type) {
	case FloatJSONField:
		f.EnumValues, f.States = []payload.FloatEntry{}, st
		f.Default = scaleDefault(f.Default, st, f.BaseField, note, fitsFloat)
		return f
	case IntegerJSONField:
		f.EnumValues, f.States = []payload.IntegerEntry{}, st
		f.Default = scaleDefault(f.Default, st, f.BaseField, note, fitsInteger)
		return f
	case UnsignedJSONField:
		f.EnumValues, f.States = []payload.UnsignedEntry{}, st
		f.Default = scaleDefault(f.Default, st, f.BaseField, note, fitsUnsigned)
		return f
	case BooleanJSONField:
		f.EnumValues, f.States = []payload.BooleanEntry{}, st
		if f.Default == nil || !scales(st, f.BaseField) {
			return f
		}
		d := scale(f.BaseField, lo.Ternary(*f.Default, 1.0, 0.0))
		if d != 0 && d != 1 {
			noteDrop(note, *f.Default, d)
			f.Default = nil
			return f
		}
		f.Default = new(d == 1)
		return f
	}
	panic(fmt.Sprintf("v1: a %T field takes no states", v))
}

// fitsFloat keeps NaN, which a float default held before.
func fitsFloat(d float64) bool { return !math.IsInf(d, 0) }

func fitsInteger(d float64) bool {
	return d == math.Trunc(d) && d >= math.MinInt64 && d < 1<<63
}

func fitsUnsigned(d float64) bool { return d == math.Trunc(d) && d >= 0 && d < 1<<64 }

// scales reports whether the default of a field with base b and states st scales.
func scales(st *States, b v0.BaseField) bool {
	return st != nil && (b.Scale != 1 || b.Offset != 0)
}

// scale returns v scaled by b.
func scale(b v0.BaseField, v float64) float64 { return v*b.Scale + b.Offset }

// scaleDefault returns d, the default of a field with base b and states st, scaled when
// it scales. It returns nil and notes the drop when fits rejects the scaled value.
func scaleDefault[N ~float64 | ~int64 | ~uint64](
	d *N,
	st *States,
	b v0.BaseField,
	note func(change string),
	fits func(float64) bool,
) *N {
	if d == nil || !scales(st, b) {
		return d
	}
	scaled := scale(b, float64(*d))
	if !fits(scaled) {
		noteDrop(note, *d, scaled)
		return nil
	}
	return new(N(scaled))
}

func noteDrop(note func(change string), d any, scaled float64) {
	note(fmt.Sprintf(
		"default %v was dropped: its scaled value %v does not fit the field",
		d,
		scaled,
	))
}
