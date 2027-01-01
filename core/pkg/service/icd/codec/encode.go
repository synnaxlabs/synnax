// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package codec

import (
	"bytes"
	"encoding/json/jsontext"
	"fmt"
	"math"
	"slices"
	"strconv"
	"uuid"

	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/x/errors"
	xjson "github.com/synnaxlabs/x/json"
	"github.com/synnaxlabs/x/payload"
	xstrconv "github.com/synnaxlabs/x/strconv"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// JSONEncoder encodes samples into the documents of one JSON message. It is not safe
// for concurrent use.
type JSONEncoder struct {
	name     string
	template xjson.Template
	slots    encodeSlots
	// checked holds the text that the last Check wrote, for the next Check to reuse.
	checked []byte
}

// encodeSlots fills the slots of a JSONEncoder's template with the samples of one
// Encode.
type encodeSlots struct {
	// fields holds the field of each binding.
	fields []encodeField
	// sources holds the source of each field of the template.
	sources []source
	samples [][]byte
}

// source gives a field of the template its value at each encode.
type source struct {
	// generate is the generator of a default that takes a new value at each encode, or
	// nil.
	generate generator
	// binding is the index of the field's binding, or -1 for a default.
	binding int
}

// unbound is the source of a field that writes a literal.
var unbound = source{binding: -1}

// generator appends a new JSON value to dst.
type generator func(dst []byte) ([]byte, error)

// fieldDefault is the JSON text of a field's default, or the generator of a default
// that takes a new value at each encode. The zero value is no default.
type fieldDefault struct {
	literal  []byte
	generate generator
	// err is why the field cannot send the default, such as NaN, or a value that no
	// word has.
	err error
}

func (d fieldDefault) defined() bool {
	return d.literal != nil || d.generate != nil || d.err != nil
}

func (d fieldDefault) append(dst []byte) ([]byte, error) {
	if d.err != nil {
		return nil, errors.Wrap(d.err, "default")
	}
	if d.generate != nil {
		return d.generate(dst)
	}
	if d.literal == nil {
		return nil, errors.New("no sample and no default")
	}
	return append(dst, d.literal...), nil
}

type encodeField struct {
	name    string
	kind    payload.Kind
	encoder *xjson.Encoder
	// fallback is the default that a nil sample writes.
	fallback fieldDefault
	// scaled is true when the field's scale or offset changes its value.
	scaled bool
	// converted is true when the number of a sample needs a scale, a rounding, a range
	// check, or a change to a boolean before encode writes it.
	converted     bool
	scale, offset float64
	// base holds the min and max of the field.
	base icd.BaseField
	// narrow is true for float32 samples, which check against each limit at float32
	// precision, so a command at a limit passes.
	narrow bool
	// worded is true when the field has words, so it writes only the word of a value.
	worded bool
	// sample is the last sample that Check passed, and text is its JSON text, which
	// encode writes again for an equal sample. cached is false before the first.
	sample, text []byte
	cached       bool
}

// atLimit returns the limit of b that v equals at float32 precision when narrow is
// true, or else v.
func atLimit(b icd.BaseField, narrow bool, v float64) float64 {
	if !narrow {
		return v
	}
	for _, limit := range [...]*float64{b.Min, b.Max} {
		if limit != nil && float32(v) == float32(*limit) {
			return *limit
		}
	}
	return v
}

// NewJSONEncoder returns an encoder of the documents of m. A document holds the value
// of m's value rule, the sample of each bound field, and the default of each other
// field. A bound field whose default JSON cannot hold, such as NaN, fails each encode
// of a nil sample. The fields at or inside the pointer of a present rule give it its
// value. A scaled field writes its sample before the scale and offset, and an integer
// field rounds it to the nearest integer. A number channel writes to any number or
// boolean field, and a boolean field takes only 0 and 1 from one. NewJSONEncoder
// returns an error wrapping validate.ErrValidation when:
//   - a bound field's scale is zero
//   - a field has no binding and no default
//   - a field has no binding and a default that JSON cannot hold, such as NaN
//   - a field's default is not valid or is outside its min and max, bound or not
//   - a binding names no field of m, or a field has two bindings
//   - a binding's data type does not write to its field's kind
//   - a scaled field's channel is not a float
//   - two pointers are equal, or one holds the other
//   - a pointer holds an array index, which a document cannot place
//   - no field is at or inside the pointer of a present rule
func NewJSONEncoder(m JSONMessage) (*JSONEncoder, error) {
	e, err := newJSONEncoder(m, stop)
	if err != nil {
		return nil, errors.Wrapf(err, "message %s", m.Name)
	}
	return e, nil
}

// CheckJSON checks m as NewJSONEncoder does, and passes each error that it finds to
// report, in the order that NewJSONEncoder finds them. It returns the first error that
// report returns.
func CheckJSON(m JSONMessage, report Report) error {
	_, err := newJSONEncoder(m, named(m.Name, report))
	return err
}

// null is the JSON text of the placeholder value of a field that fails.
var null = []byte("null")

// newJSONEncoder returns the encoder of m. It passes each error to report, and goes on
// with a placeholder for the part that failed when report returns nil.
func newJSONEncoder(m JSONMessage, report Report) (*JSONEncoder, error) {
	bound, err := bindingIndexes(m.Payload.Fields, jsonBase, m.Bindings, report)
	if err != nil {
		return nil, err
	}
	e := &JSONEncoder{
		name:  m.Name,
		slots: encodeSlots{fields: make([]encodeField, len(m.Bindings))},
	}
	var fields []xjson.TemplateField
	add := func(f xjson.TemplateField, src source) {
		fields = append(fields, f)
		e.slots.sources = append(e.slots.sources, src)
	}
	present, err := matchOf(m.Payload.Match, report, add)
	if err != nil {
		return nil, err
	}
	for _, f := range m.Payload.Fields {
		b := f.Base()
		at := func(key icd.FieldKey, err error) error {
			return report(key, errors.Wrapf(err, "field %s", b.Name))
		}
		pointer, err := memberPointer(b.Pointer)
		if err == nil && f.Variant == nil {
			err = errUntyped
		}
		if err != nil {
			if err = at(icd.FieldKey{}, err); err != nil {
				return nil, err
			}
			continue
		}
		tf := xjson.TemplateField{Label: "field " + b.Name, Pointer: pointer}
		src, err := e.templateField(&tf, m, f, bound, at)
		if err != nil {
			return nil, err
		}
		add(tf, src)
	}
	if present != nil {
		if err = checkPresent(present.Pointer, fields); err != nil {
			if err = report(icd.FieldKey{}, errors.Wrap(err, "match")); err != nil {
				return nil, err
			}
		}
	}
	if e.template, err = xjson.NewTemplate(fields); err != nil {
		if err = report(icd.FieldKey{}, err); err != nil {
			return nil, err
		}
	}
	return e, nil
}

func jsonBase(f icd.JSONField) icd.BaseField { return f.Base().BaseField }

// matchOf returns match when it is a present match, or else adds the template field of
// match, a literal, with add. It returns nil for a nil match, and passes the error of a
// literal that fails to report.
func matchOf(
	match *icd.JSONMatch,
	report Report,
	add func(f xjson.TemplateField, src source),
) (*icd.PresentJSONMatch, error) {
	if match == nil {
		return nil, nil
	}
	if p, ok := match.Variant.(icd.PresentJSONMatch); ok {
		return &p, nil
	}
	f, err := matchLiteral(*match)
	if err != nil {
		return nil, report(icd.FieldKey{}, errors.Wrap(err, "match"))
	}
	add(f, unbound)
	return nil, nil
}

// templateField sets the value of tf, the template field of f: the default of f, or a
// slot for the binding of f in bound. It returns the source of f, and stores the encode
// field of a bound f in e. It passes each error of f to at, with the key of f when the
// error depends on the binding of f, and gives a field that fails a null placeholder.
func (e *JSONEncoder) templateField(
	tf *xjson.TemplateField,
	m JSONMessage,
	f icd.JSONField,
	bound map[icd.FieldKey]int,
	at func(key icd.FieldKey, err error) error,
) (source, error) {
	b := f.Base()
	binding, ok := bound[b.Key]
	def, err := defaultOf(f, m.Enumerations)
	if err != nil {
		if err = at(icd.FieldKey{}, errors.Wrap(err, "default")); err != nil {
			return source{}, err
		}
		if !ok {
			tf.Literal = null
			return unbound, nil
		}
	}
	if !ok {
		switch {
		case def.err != nil:
			err = errors.Wrap(def.err, "default")
		case !def.defined():
			err = ErrUnfilled
		default:
			tf.Literal = def.literal
			return source{generate: def.generate, binding: -1}, nil
		}
		if err = at(b.Key, err); err != nil {
			return source{}, err
		}
		tf.Literal = null
		return unbound, nil
	}
	ef, err := newEncodeField(f, m.Bindings[binding].DataType, m.Enumerations)
	if err != nil {
		if err = at(b.Key, err); err != nil {
			return source{}, err
		}
		tf.Literal = null
		return unbound, nil
	}
	ef.fallback = def
	e.slots.fields[binding] = ef
	return source{binding: binding}, nil
}

// ErrUnfilled is the error of a field that a message sends with no binding and no
// default.
var ErrUnfilled = errors.Wrap(validate.ErrValidation, "needs a channel or a default")

// Report takes each error that a check of a message finds. field is the key of the
// field whose binding the error depends on, or the zero key for an error of the ICD
// alone. Report returns nil to go on past the error, or the error to return.
type Report func(field icd.FieldKey, err error) error

// stop is the Report of an encoder, which returns the first error.
func stop(_ icd.FieldKey, err error) error { return err }

// named returns the Report that passes each error to report, wrapped with the name of
// the message.
func named(name string, report Report) Report {
	return func(field icd.FieldKey, err error) error {
		return report(field, errors.Wrapf(err, "message %s", name))
	}
}

// bindingIndexes returns the index of the binding of each bound field of fields. base
// returns the base of a field. It passes to report the error of a binding that names no
// field of fields, or a field that an earlier binding names, and leaves the binding
// out.
func bindingIndexes[F any](
	fields []F,
	base func(F) icd.BaseField,
	bindings []Binding,
	report Report,
) (map[icd.FieldKey]int, error) {
	byKey := make(map[icd.FieldKey]icd.BaseField, len(fields))
	for _, f := range fields {
		b := base(f)
		byKey[b.Key] = b
	}
	indexes := make(map[icd.FieldKey]int, len(bindings))
	for i, binding := range bindings {
		b, ok := byKey[binding.Field]
		var err error
		if !ok {
			err = errors.Wrapf(
				validate.ErrValidation, "field %s does not exist", binding.Field,
			)
		} else if _, ok = indexes[b.Key]; ok {
			err = errors.Wrapf(
				validate.ErrValidation, "field %s has more than one binding", b.Name,
			)
		} else {
			indexes[b.Key] = i
			continue
		}
		if err = report(binding.Field, err); err != nil {
			return nil, err
		}
	}
	return indexes, nil
}

// memberPointer parses text as a pointer that names object members. It returns an error
// wrapping validate.ErrValidation for an array index, since a decoder reads one as an
// element.
func memberPointer(text string) (xjson.Pointer, error) {
	pointer, err := xjson.ParsePointer(text)
	if err != nil {
		return nil, err
	}
	if pointer.HasArrayIndex() {
		return nil, errors.Wrapf(
			validate.ErrValidation,
			"pointer %q holds an array index, which a document cannot place",
			text,
		)
	}
	return pointer, nil
}

// checkWrite returns an error wrapping validate.ErrValidation when samples of dt cannot
// write a field of kind k, or when the field is scaled and dt is not a float.
func checkWrite(k payload.Kind, scaled bool, dt telem.DataType) error {
	if !writes(k, dt) {
		return errors.Wrapf(
			validate.ErrValidation, "cannot write %s channels to %s fields", dt, k,
		)
	}
	if scaled && dt != telem.Float32T && dt != telem.Float64T {
		return errors.Wrapf(
			validate.ErrValidation,
			"a scaled field requires a float channel, not %s",
			dt,
		)
	}
	return nil
}

// writes reports whether samples of dt write to a field of kind k.
func writes(k payload.Kind, dt telem.DataType) bool {
	dk, ok := payload.KindOf(dt)
	return ok && (dk == k || (numeric(dk) && numeric(k)))
}

// numeric reports whether k holds numbers or booleans.
func numeric(k payload.Kind) bool {
	switch k {
	case payload.KindFloat, payload.KindInteger, payload.KindUnsigned,
		payload.KindBoolean:
		return true
	case payload.KindString, payload.KindTimestamp, payload.KindJSON,
		payload.KindUUID, payload.KindBytes:
		return false
	default:
		panic(errors.Newf("codec: unknown kind %s", k))
	}
}

func newEncodeField(
	jf icd.JSONField,
	dt telem.DataType,
	enumerations map[enumeration.Key]enumeration.Enumeration,
) (encodeField, error) {
	b := jf.Base()
	if err := icd.CheckScale(b.Scale); err != nil {
		return encodeField{}, errors.Wrap(validate.ErrValidation, err.Error())
	}
	f := encodeField{
		name:   b.Name,
		scaled: b.Scale != 1 || b.Offset != 0,
		scale:  b.Scale,
		offset: b.Offset,
		base:   b.BaseField,
		narrow: dt == telem.Float32T,
	}
	kind := jf.Type()
	sample, err := sampleField(jf, dt, enumerations)
	if err != nil {
		return encodeField{}, err
	}
	if err := checkWrite(kind, f.scaled, dt); err != nil {
		return encodeField{}, err
	}
	st := icd.StatesOf(jf)
	f.worded = st != nil && len(st.Words) > 0
	bounded := b.Min != nil || b.Max != nil
	f.kind, f.converted = kind, converted(kind, dt, f.scaled, bounded)
	if kind == payload.KindBoolean && f.converted {
		sample.Type = xjson.Number
	}
	if kind != payload.KindJSON {
		if f.encoder, err = xjson.NewEncoder(sample); err != nil {
			return encodeField{}, err
		}
	}
	return f, nil
}

// sampleField returns the xjson field that writes a sample of dt as a value of jf. It
// returns the error of enumsOf.
func sampleField(
	jf icd.JSONField,
	dt telem.DataType,
	enumerations map[enumeration.Key]enumeration.Enumeration,
) (xjson.Field, error) {
	enums, err := enumsOf(jf, enumerations)
	if err != nil {
		return xjson.Field{}, err
	}
	f := xjson.Field{DataType: dt, Enums: enums, Type: xjson.Number}
	switch v := jf.Variant.(type) {
	case icd.StringJSONField, icd.UUIDJSONField, icd.BytesJSONField:
		f.Type = xjson.String
	case icd.BooleanJSONField:
		f.Type = xjson.Boolean
	case icd.TimestampJSONField:
		f.TimeFormat = v.TimeFormat
	}
	return f, nil
}

// converted reports whether a field of kind k changes or checks the number that an
// encoder writes for a sample of dt. A bounded number field checks it against its min
// and max.
func converted(k payload.Kind, dt telem.DataType, scaled, bounded bool) bool {
	dk, _ := payload.KindOf(dt)
	switch k {
	case payload.KindFloat:
		return scaled || bounded
	case payload.KindInteger, payload.KindUnsigned:
		return scaled || bounded || dk != k
	case payload.KindBoolean:
		return dk != payload.KindBoolean
	case payload.KindString, payload.KindTimestamp, payload.KindJSON,
		payload.KindUUID, payload.KindBytes:
		return false
	default:
		panic(errors.Newf("codec: unknown kind %s", k))
	}
}

// checkPresent returns an error when no field in fields is at or inside pointer, the
// pointer of a present rule.
func checkPresent(pointer string, fields []xjson.TemplateField) error {
	at, err := xjson.ParsePointer(pointer)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(fields, func(f xjson.TemplateField) bool {
		return f.Pointer.HasPrefix(at)
	}) {
		return nil
	}
	return errors.Wrapf(validate.ErrValidation, "no field is at or inside %q", pointer)
}

// matchLiteral returns the template field that writes the value of m.
func matchLiteral(m icd.JSONMatch) (xjson.TemplateField, error) {
	pointer, err := memberPointer(m.Base().Pointer)
	if err != nil {
		return xjson.TemplateField{}, err
	}
	f := xjson.TemplateField{Label: "match", Pointer: pointer}
	switch v := m.Variant.(type) {
	case icd.FloatJSONMatch:
		f.Literal, err = xjson.AppendFloat(nil, float64(v.Value))
	case icd.IntegerJSONMatch:
		f.Literal = strconv.AppendInt(nil, int64(v.Value), 10)
	case icd.UnsignedJSONMatch:
		f.Literal = strconv.AppendUint(nil, uint64(v.Value), 10)
	case icd.StringJSONMatch:
		f.Literal, err = quote(v.Value)
	case icd.BooleanJSONMatch:
		f.Literal = strconv.AppendBool(nil, v.Value)
	default:
		return xjson.TemplateField{}, errUntyped
	}
	if err != nil {
		return xjson.TemplateField{}, err
	}
	return f, nil
}

// CheckDefault returns a validation error when f cannot send its default, such as NaN,
// JSON text that is not valid, a number that decodes outside the min and max of f, or a
// value that no word of f has. enumerations holds the enumeration that f links. The
// error does not name the default, so the caller adds the path of the value.
func CheckDefault(
	f icd.JSONField,
	enumerations map[enumeration.Key]enumeration.Enumeration,
) error {
	d, err := defaultOf(f, enumerations)
	if err != nil {
		return err
	}
	return d.err
}

// defaultOf returns the default of jf, or the zero fieldDefault when jf has none. A
// field with words sends the first word whose entry has the default's value, read from
// enumerations. A default that the field cannot send returns no error, and the
// fieldDefault holds it. Its errors do not name the default.
func defaultOf(
	jf icd.JSONField,
	enumerations map[enumeration.Key]enumeration.Enumeration,
) (fieldDefault, error) {
	if err := icd.CheckDefault(jf); err != nil {
		return fieldDefault{}, err
	}
	var (
		d   fieldDefault
		err error
	)
	switch v := jf.Variant.(type) {
	case icd.FloatJSONField:
		if v.Default != nil {
			d.literal, d.err = xjson.AppendFloat(nil, float64(*v.Default))
		}
	case icd.TimestampJSONField:
		if v.Default != nil {
			d.literal, d.generate, err = timestampDefault(v)
		}
	case icd.UUIDJSONField:
		if v.Default != nil {
			d.literal, d.generate, err = uuidDefault(*v.Default)
		}
	case nil:
		err = errUntyped
	default:
		d.literal, err = defaultText(jf)
	}
	if err != nil {
		return fieldDefault{}, err
	}
	if st := icd.StatesOf(jf); st != nil && len(st.Words) > 0 && d.err == nil {
		if v, ok := icd.NumberDefault(jf); ok {
			d.literal, d.err = defaultWord(*st, v, enumerations)
		}
	}
	return d, nil
}

// defaultWord returns the JSON text of the first word of st whose entry has value v.
func defaultWord(
	st icd.States,
	v float64,
	enumerations map[enumeration.Key]enumeration.Enumeration,
) ([]byte, error) {
	values, err := icd.WordValues(st, enumerations)
	if err != nil {
		return nil, errors.Wrap(err, "states")
	}
	i := slices.Index(values, v)
	if i < 0 {
		return nil, errors.Wrapf(
			validate.ErrValidation,
			"no word has the value %s",
			xstrconv.FormatFloat(v, 64),
		)
	}
	return quote(st.Words[i].Text)
}

// defaultText returns the JSON text of the default of an integer, unsigned, boolean,
// string, JSON, or bytes field, or nil when jf has none.
func defaultText(jf icd.JSONField) ([]byte, error) {
	switch v := jf.Variant.(type) {
	case icd.IntegerJSONField:
		if v.Default != nil {
			return strconv.AppendInt(nil, int64(*v.Default), 10), nil
		}
	case icd.UnsignedJSONField:
		if v.Default != nil {
			return strconv.AppendUint(nil, uint64(*v.Default), 10), nil
		}
	case icd.BooleanJSONField:
		if v.Default != nil {
			return strconv.AppendBool(nil, *v.Default), nil
		}
	case icd.StringJSONField:
		if v.Default != nil {
			return quote(*v.Default)
		}
	case icd.JSONJSONField:
		if v.Default != nil {
			return jsonText(*v.Default)
		}
	case icd.BytesJSONField:
		if v.Default != nil {
			return quote(*v.Default)
		}
	}
	return nil, nil
}

func timestampDefault(f icd.TimestampJSONField) ([]byte, generator, error) {
	enc, err := xjson.NewEncoder(
		xjson.Field{DataType: telem.TimestampT, TimeFormat: f.TimeFormat},
	)
	if err != nil {
		return nil, nil, err
	}
	switch d := f.Default.Variant.(type) {
	case icd.ConstantTimestampDefault:
		literal, err := enc.Append(nil, telem.NewSeriesV(d.Value).Data)
		return literal, nil, err
	case icd.NowTimestampDefault:
		return nil, func(dst []byte) ([]byte, error) {
			var sample [8]byte
			telem.ByteOrder.PutUint64(sample[:], uint64(telem.Now()))
			return enc.Append(dst, sample[:])
		}, nil
	case nil:
	}
	return nil, nil, errUntyped
}

func uuidDefault(d icd.UUIDDefault) ([]byte, generator, error) {
	switch d := d.Variant.(type) {
	case icd.ConstantUUIDDefault:
		text, err := appendUUID(nil, d.Value)
		return text, nil, err
	case icd.RandomUUIDDefault:
		return nil, func(dst []byte) ([]byte, error) {
			return appendUUID(dst, uuid.NewV4())
		}, nil
	case nil:
	}
	return nil, nil, errUntyped
}

// appendUUID appends id to dst as a JSON string.
func appendUUID(dst []byte, id uuid.UUID) ([]byte, error) {
	dst, err := id.AppendText(append(dst, '"'))
	if err != nil {
		return nil, err
	}
	return append(dst, '"'), nil
}

func quote(s string) ([]byte, error) {
	text, err := jsontext.AppendQuote(nil, s)
	if err != nil {
		return nil, errors.Wrap(validate.ErrValidation, err.Error())
	}
	return text, nil
}

// Encode appends the document of samples to dst. samples holds one sample for each
// binding, in binding order. A variable-density sample is its data alone, without a
// length, and a nil sample writes the default of its field. Encode returns an error
// wrapping validate.ErrValidation when a field cannot hold its sample or the sample,
// rounded for an integer field, is outside the field's min and max, and an error when
// a nil sample's field has no default.
func (e *JSONEncoder) Encode(dst []byte, samples [][]byte) ([]byte, error) {
	e.slots.samples = samples
	out, err := e.template.Append(dst, &e.slots)
	e.slots.samples = nil
	if err != nil {
		return nil, errors.Wrapf(err, "message %s", e.name)
	}
	return out, nil
}

// Ready reports whether each field has a sample or a default, so Encode has a value for
// it. samples is as in Encode.
func (e *JSONEncoder) Ready(samples [][]byte) bool {
	for i, s := range samples {
		if s == nil && !e.slots.fields[i].fallback.defined() {
			return false
		}
	}
	return true
}

// Check returns the error that Encode returns when binding i holds sample, or nil when
// the field of binding i can hold sample. The next Encode of an equal sample at binding
// i reuses the text that Check wrote.
func (e *JSONEncoder) Check(i int, sample []byte) error {
	f := &e.slots.fields[i]
	out, err := f.encode(e.checked[:0], sample)
	if err != nil {
		return errors.Wrapf(err, "message %s: field %s", e.name, f.name)
	}
	e.checked = out
	// A nil sample writes a default, which can change at each encode.
	if sample != nil {
		f.sample = append(f.sample[:0], sample...)
		f.text = append(f.text[:0], out...)
		f.cached = true
	}
	return nil
}

// AppendSlot implements xjson.Slots.
func (s *encodeSlots) AppendSlot(dst []byte, field int) ([]byte, error) {
	src := &s.sources[field]
	if src.generate != nil {
		return src.generate(dst)
	}
	f := &s.fields[src.binding]
	out, err := f.encode(dst, s.samples[src.binding])
	if err != nil {
		return nil, errors.Wrapf(err, "field %s", f.name)
	}
	return out, nil
}

func (f *encodeField) encode(dst, sample []byte) ([]byte, error) {
	if sample == nil {
		return f.fallback.append(dst)
	}
	if f.cached && bytes.Equal(sample, f.sample) {
		return append(dst, f.text...), nil
	}
	if f.kind == payload.KindJSON {
		if !jsontext.Value(sample).IsValid() {
			return nil, errors.Wrap(validate.ErrValidation, "invalid JSON")
		}
		return append(dst, sample...), nil
	}
	if f.worded {
		return f.appendWord(dst, sample)
	}
	if !f.converted {
		return f.encoder.Append(dst, sample)
	}
	n, ok, err := f.encoder.Number(sample)
	if err != nil {
		return nil, err
	}
	// An enum label writes a value that the ICD names, which takes no conversion or
	// check.
	if !ok {
		return f.encoder.Append(dst, sample)
	}
	if f.kind == payload.KindInteger || f.kind == payload.KindUnsigned {
		return f.appendInteger(dst, n)
	}
	v := n.Float64()
	if err := icd.CheckRange(f.base, atLimit(f.base, f.narrow, v)); err != nil {
		return nil, err
	}
	switch f.kind {
	case payload.KindFloat:
		return xjson.AppendFloat(dst, (v-f.offset)/f.scale)
	case payload.KindBoolean:
		return appendBoolean(dst, v)
	case payload.KindInteger, payload.KindUnsigned, payload.KindString,
		payload.KindTimestamp, payload.KindJSON, payload.KindUUID, payload.KindBytes:
		fallthrough
	default:
		panic(fmt.Sprintf("codec: %s fields are never converted", f.kind))
	}
}

// appendWord appends the word of sample to dst. It returns a validation error when no
// word has the value of sample, as a device that sends words misreads a bare number.
func (f *encodeField) appendWord(dst, sample []byte) ([]byte, error) {
	n, bare, err := f.encoder.Number(sample)
	if err != nil {
		return nil, err
	}
	if bare {
		return nil, errors.Wrapf(
			validate.ErrValidation,
			"no word has the value %s",
			xstrconv.FormatFloat(n.Float64(), 64),
		)
	}
	return f.encoder.Append(dst, sample)
}

// appendBoolean appends v to dst as a JSON boolean when v is 0 or 1.
func appendBoolean(dst []byte, v float64) ([]byte, error) {
	switch v {
	case 0:
		return strconv.AppendBool(dst, false), nil
	case 1:
		return strconv.AppendBool(dst, true), nil
	}
	return nil, errors.Wrapf(
		validate.ErrValidation, "%s is not 0 or 1", xstrconv.FormatFloat(v, 64),
	)
}

// appendInteger appends n, unscaled and rounded to the nearest integer, to dst. It
// checks the limits of f against the value that the rounded integer decodes to.
func (f *encodeField) appendInteger(dst []byte, n xjson.ParsedNumber) ([]byte, error) {
	v := n.Float64()
	if f.scaled {
		v = (v - f.offset) / f.scale
	}
	r := math.Round(v)
	var err error
	if f.scaled {
		err = icd.CheckRawRange(f.base, r)
	} else {
		err = icd.CheckRange(f.base, r)
	}
	if err != nil {
		return nil, err
	}
	if !f.scaled {
		if i, ok := n.Int64(); ok && f.kind == payload.KindInteger {
			return strconv.AppendInt(dst, i, 10), nil
		}
		if u, ok := n.Uint64(); ok && f.kind == payload.KindUnsigned {
			return strconv.AppendUint(dst, u, 10), nil
		}
	}
	switch {
	case f.kind == payload.KindInteger && r >= math.MinInt64 && r < math.MaxInt64:
		return strconv.AppendInt(dst, int64(r), 10), nil
	case f.kind == payload.KindUnsigned && r >= 0 && r < math.MaxUint64:
		return strconv.AppendUint(dst, uint64(r), 10), nil
	}
	return nil, errors.Wrapf(
		validate.ErrValidation,
		"%s is out of range for %s values",
		xstrconv.FormatFloat(v, 64),
		f.kind,
	)
}
