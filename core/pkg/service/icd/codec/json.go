// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package codec converts between the payloads that ICD messages describe and channel
// samples.
package codec

import (
	"encoding/json/jsontext"
	"math"
	"slices"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/x/errors"
	xjson "github.com/synnaxlabs/x/json"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// Binding names a field of a message and the data type of the channel bound to it. A
// decode writes the field to the channel, and an encode the channel to the field.
type Binding struct {
	// Field is the key of the message field.
	Field icd.FieldKey
	// DataType is the data type of the channel.
	DataType telem.DataType
}

// Failure is a field of a document that did not decode.
type Failure struct {
	// Binding is the index of the field's binding in its message.
	Binding int
	// Missing is true when the payload has no value for the field, and the field has no
	// default that a read fills.
	Missing bool
	// Err names the field, and also the message when the decoder holds more than one.
	Err error
}

// JSONMessage is a JSON message and the fields bound to channels.
type JSONMessage struct {
	// Name identifies the message in errors.
	Name string
	// Payload is the layout of the message's documents.
	Payload icd.JSONPayload
	// Bindings name the bound fields, in sample order.
	Bindings []Binding
	// Enumerations holds the enumerations that the fields of Payload link, by key. A
	// word of a field reads and writes the value of its entry.
	Enumerations map[enumeration.Key]enumeration.Enumeration
}

// JSON decodes documents that each belong to one of several JSON messages into samples.
// It is not safe for concurrent use.
type JSON struct {
	extractor *xjson.Extractor
	// values holds the values that the match rules test, then the value of each field
	// of each message, in message order.
	values []jsontext.Value
	// ruleValues is the number of values that the match rules test.
	ruleValues int
	messages   []jsonMessage
	router     *router
	// failures holds the failures of the last decode.
	failures []Failure
	// bare is true when a field or a match rule reads the root of a document.
	bare bool
	// quoted holds the last document that is not JSON as a JSON string.
	quoted []byte
}

type jsonMessage struct {
	name   string
	fields []jsonField
	// values are the values of fields, a part of JSON.values.
	values []jsontext.Value
}

type jsonField struct {
	name     string
	pointer  xjson.Pointer
	kind     payload.Kind
	dataType telem.DataType
	// scaled is true when the field's scale or offset changes its value.
	scaled        bool
	scale, offset float64
	// number reads the JSON number of a scaled field as a float64.
	number *xjson.Decoder
	// scratch holds the float64 sample that number reads.
	scratch []byte
	// sample converts a JSON value to a sample of the channel's data type.
	sample *xjson.Decoder
	// fallback is the sample used when a document has no value. A field with no
	// fallback requires a value.
	fallback []byte
}

// NewJSON returns a JSON decoder for messages that share one source of documents. A
// document belongs to the message whose match rule it meets, or else to the message
// with no rule. NewJSON returns an error wrapping validate.ErrValidation when:
//   - two value rules test different pointers
//   - one document value can meet two value rules
//   - a present rule tests the pointer of another rule, or a value that holds it
//   - two messages have no match rule
//   - a binding names no field of its message
//   - a field's kind does not convert to its binding's data type
//   - a bound field's scale is zero
func NewJSON(messages []JSONMessage) (*JSON, error) {
	r, err := newRouter(messages)
	if err != nil {
		return nil, err
	}
	pointers := r.pointers()
	j := &JSON{
		messages:   make([]jsonMessage, len(messages)),
		router:     r,
		ruleValues: len(pointers),
	}
	for i, m := range messages {
		if j.messages[i], err = newJSONMessage(m); err != nil {
			return nil, errors.Wrapf(err, "message %s", m.Name)
		}
		for _, f := range j.messages[i].fields {
			pointers = append(pointers, f.pointer)
		}
	}
	j.bare = slices.ContainsFunc(pointers, func(p xjson.Pointer) bool {
		return len(p) == 0
	})
	j.extractor = xjson.NewExtractor(pointers)
	j.values = make([]jsontext.Value, len(pointers))
	values := j.values[j.ruleValues:]
	for i := range j.messages {
		m := &j.messages[i]
		m.values, values = values[:len(m.fields)], values[len(m.fields):]
	}
	return j, nil
}

// boundFields returns the field of fields that each binding names, in binding order.
// key returns the key of a field. It returns an error wrapping validate.ErrValidation
// when a binding names no field.
func boundFields[F any](
	fields []F,
	key func(F) icd.FieldKey,
	bindings []Binding,
) ([]F, error) {
	byKey := make(map[icd.FieldKey]F, len(fields))
	for _, f := range fields {
		byKey[key(f)] = f
	}
	bound := make([]F, len(bindings))
	for i, b := range bindings {
		f, ok := byKey[b.Field]
		if !ok {
			return nil, errors.Wrapf(
				validate.ErrValidation, "field %s does not exist", b.Field,
			)
		}
		bound[i] = f
	}
	return bound, nil
}

func jsonKey(f icd.JSONField) icd.FieldKey { return f.Base().Key }

func newJSONMessage(m JSONMessage) (jsonMessage, error) {
	fields, err := boundFields(m.Payload.Fields, jsonKey, m.Bindings)
	if err != nil {
		return jsonMessage{}, err
	}
	msg := jsonMessage{name: m.Name, fields: make([]jsonField, len(fields))}
	for i, f := range fields {
		msg.fields[i], err = newJSONField(f, m.Bindings[i].DataType, m.Enumerations)
		if err != nil {
			return jsonMessage{}, errors.Wrapf(err, "field %s", f.Base().Name)
		}
	}
	return msg, nil
}

// Converts reports whether a field of kind k converts to samples of dt. A number or
// boolean also converts to a float, and an unsigned number or boolean to any integer. A
// scaled field converts only to a float.
func Converts(k payload.Kind, dt telem.DataType, scaled bool) bool {
	dk, ok := payload.KindOf(dt)
	if !ok || (scaled && dk != payload.KindFloat) {
		return false
	}
	if dk == k {
		return true
	}
	switch dk {
	case payload.KindFloat:
		return k == payload.KindInteger || k == payload.KindUnsigned ||
			k == payload.KindBoolean
	case payload.KindInteger:
		return k == payload.KindUnsigned || k == payload.KindBoolean
	case payload.KindUnsigned:
		return k == payload.KindBoolean
	case payload.KindString, payload.KindBoolean, payload.KindTimestamp,
		payload.KindJSON, payload.KindUUID, payload.KindBytes:
	}
	return false
}

func newJSONField(
	f icd.JSONField,
	dt telem.DataType,
	enumerations map[enumeration.Key]enumeration.Enumeration,
) (jsonField, error) {
	b := f.Base()
	if err := icd.CheckScale(b.Scale); err != nil {
		return jsonField{}, errors.Wrap(validate.ErrValidation, err.Error())
	}
	pointer, err := xjson.ParsePointer(b.Pointer)
	if err != nil {
		return jsonField{}, err
	}
	field := jsonField{
		name:     b.Name,
		pointer:  pointer,
		dataType: dt,
		scale:    b.Scale,
		offset:   b.Offset,
	}
	v, err := field.readVariant(f, enumerations)
	if err != nil {
		return jsonField{}, err
	}
	if err = field.compile(v); err != nil {
		return jsonField{}, err
	}
	return field, nil
}

// jsonVariant is what the variant of a JSON field sets: the options of its samples and
// its default.
type jsonVariant struct {
	sample xjson.Field
	// fallback is the default of a field that is not a float, as a JSON value.
	fallback     jsontext.Value
	floatDefault *payload.Float
	// entryDefault is true when the default is an entry value, which takes no scale.
	entryDefault bool
}

// readTimestampDefault sets the fallback of a timestamp field from d, if any. A now
// default is the time of a send, so a read ignores it.
func (f *jsonField) readTimestampDefault(d *icd.TimestampDefault) error {
	if d == nil {
		return nil
	}
	switch v := d.Variant.(type) {
	case icd.ConstantTimestampDefault:
		f.fallback = telem.ByteOrder.AppendUint64(nil, uint64(v.Value))
	case icd.NowTimestampDefault:
	case nil:
		return errUntypedDefault
	}
	return nil
}

// readUUIDDefault sets the fallback of a UUID field from d, if any. A random default
// is a new UUID for each send, so a read ignores it.
func (f *jsonField) readUUIDDefault(d *icd.UUIDDefault) error {
	if d == nil {
		return nil
	}
	switch v := d.Variant.(type) {
	case icd.ConstantUUIDDefault:
		f.fallback = v.Value[:]
	case icd.RandomUUIDDefault:
	case nil:
		return errUntypedDefault
	}
	return nil
}

// readVariant sets the kind of f from jf, and the fallback of a timestamp or UUID
// field. It returns the rest of what the variant sets.
func (f *jsonField) readVariant(
	jf icd.JSONField,
	enumerations map[enumeration.Key]enumeration.Enumeration,
) (jsonVariant, error) {
	f.kind = jf.Type()
	enums, err := enumsOf(jf, enumerations)
	if err != nil {
		return jsonVariant{}, err
	}
	out := jsonVariant{
		sample:       xjson.Field{DataType: f.dataType, Enums: enums},
		entryDefault: icd.Worded(jf),
	}
	switch v := jf.Variant.(type) {
	case icd.FloatJSONField:
		out.floatDefault = v.Default
		return out, nil
	case icd.IntegerJSONField:
		out.sample.Range = new(telem.Int64T)
	case icd.UnsignedJSONField:
		out.sample.Range = new(telem.Uint64T)
	case icd.TimestampJSONField:
		out.sample.TimeFormat = v.TimeFormat
		if err = f.readTimestampDefault(v.Default); err != nil {
			return jsonVariant{}, err
		}
		return out, nil
	case icd.UUIDJSONField:
		if err = f.readUUIDDefault(v.Default); err != nil {
			return jsonVariant{}, err
		}
		return out, nil
	case nil:
		return jsonVariant{}, errUntyped
	}
	if out.fallback, err = defaultText(jf); err != nil {
		return jsonVariant{}, errors.Wrap(err, "default")
	}
	return out, nil
}

var (
	errUntyped        = errors.Wrap(validate.ErrValidation, "type is required")
	errUntypedDefault = errors.Wrap(errUntyped, "default")
)

// enumsOf returns the enum labels of jf: each word of its states with the value of its
// entry from enumerations, in word order, or else its enum values. It returns the error
// of icd.WordValues.
func enumsOf(
	jf icd.JSONField,
	enumerations map[enumeration.Key]enumeration.Enumeration,
) ([]xjson.Enum, error) {
	if st := icd.StatesOf(jf); st != nil {
		values, err := icd.WordValues(*st, enumerations)
		if err != nil {
			return nil, errors.Wrap(err, "states")
		}
		return lo.Map(st.Words, func(w icd.Word, i int) xjson.Enum {
			return xjson.NewEnum(w.Text, values[i])
		}), nil
	}
	return enumValuesOf(jf), nil
}

// enumValuesOf returns the enum labels of the enum values of jf.
func enumValuesOf(jf icd.JSONField) []xjson.Enum {
	switch v := jf.Variant.(type) {
	case icd.FloatJSONField:
		return lo.Map(v.EnumValues, func(e payload.FloatEntry, _ int) xjson.Enum {
			return xjson.NewEnum(e.Label, float64(e.Value))
		})
	case icd.IntegerJSONField:
		return lo.Map(v.EnumValues, func(e payload.IntegerEntry, _ int) xjson.Enum {
			return xjson.NewEnum(e.Label, int64(e.Value))
		})
	case icd.UnsignedJSONField:
		return lo.Map(v.EnumValues, func(e payload.UnsignedEntry, _ int) xjson.Enum {
			return xjson.NewEnum(e.Label, uint64(e.Value))
		})
	case icd.StringJSONField:
		return lo.Map(v.EnumValues, func(e payload.StringEntry, _ int) xjson.Enum {
			return xjson.NewEnum(e.Label, e.Value)
		})
	case icd.BooleanJSONField:
		return lo.Map(v.EnumValues, func(e payload.BooleanEntry, _ int) xjson.Enum {
			return xjson.NewEnum(e.Label, boolSample(e.Value))
		})
	}
	return nil
}

// compile checks that the kind of f converts to its data type, then builds the decoders
// of f from v and sets its fallback from the default of v.
func (f *jsonField) compile(v jsonVariant) error {
	if !Converts(f.kind, f.dataType, false) {
		return errors.Wrapf(
			validate.ErrValidation,
			"cannot write %s values to %s channels",
			f.kind,
			f.dataType,
		)
	}
	f.scaled = f.scale != 1 || f.offset != 0
	if !Converts(f.kind, f.dataType, f.scaled) {
		return errors.Wrapf(
			validate.ErrValidation,
			"a scaled field requires a float channel, not %s",
			f.dataType,
		)
	}
	var err error
	if f.scaled {
		// The enums of number fail a string that is no label as an unknown label. A
		// label itself goes to sample.
		numberField := xjson.Field{
			DataType: telem.Float64T,
			Enums:    v.sample.Enums,
			Range:    v.sample.Range,
		}
		if f.number, err = xjson.NewDecoder(numberField); err != nil {
			return err
		}
		// A scaled value need not be an integer.
		v.sample.Range = nil
	}
	if f.sample, err = xjson.NewDecoder(v.sample); err != nil {
		return err
	}
	appendFloat, decode := f.appendFloat, f.decode
	if v.entryDefault {
		appendFloat, decode = f.sample.AppendFloat, f.sample.Append
	}
	switch {
	case v.floatDefault != nil:
		f.fallback, err = appendFloat(nil, float64(*v.floatDefault))
	case v.fallback != nil:
		f.fallback, err = decode(nil, v.fallback)
	}
	if err != nil {
		return errors.Wrap(err, "default")
	}
	return nil
}

func boolSample(v bool) uint8 {
	if v {
		return 1
	}
	return 0
}

// decode appends the sample of raw to dst.
func (f *jsonField) decode(dst []byte, raw jsontext.Value) ([]byte, error) {
	boolean := f.kind == payload.KindBoolean
	if boolean && raw.Kind() == '0' {
		return nil, errors.Wrapf(
			validate.ErrValidation, "expected a boolean, got number %s", raw,
		)
	}
	if raw.Kind() == '"' && (boolean || f.scaled) {
		// An enum label maps straight to a channel value, which takes no scale.
		if f.sample.Labeled(raw) {
			return f.sample.Append(dst, raw)
		}
		if boolean {
			return nil, errors.Wrapf(
				validate.ErrValidation, "expected a boolean, got string %s", raw,
			)
		}
	}
	if !f.scaled {
		return f.sample.Append(dst, raw)
	}
	var err error
	if f.scratch, err = f.number.Append(f.scratch[:0], raw); err != nil {
		return nil, err
	}
	return f.appendFloat(dst, math.Float64frombits(telem.ByteOrder.Uint64(f.scratch)))
}

// appendFloat appends the sample of v to dst, scaled when the field scales.
func (f *jsonField) appendFloat(dst []byte, v float64) ([]byte, error) {
	if f.scaled {
		v = v*f.scale + f.offset
	}
	return f.sample.AppendFloat(dst, v)
}

// Decode finds the message that doc belongs to and appends one sample for each of its
// bindings to samples[message]. samples holds an entry for each message in NewJSON
// order, and each entry holds one slice for each binding, in binding order. ok is
// false, and Decode appends nothing, when doc belongs to no message. Decode returns an
// error, appending nothing, when doc is not JSON or meets two match rules. When a field
// or a match rule reads the root of a document, a doc that is not JSON reads as a JSON
// string, so it fails only when it is not UTF-8.
//
// failures holds each field whose value does not convert, or that has no value and no
// default. A failed field appends no sample, and the other fields still append.
// failures is nil when every field decodes, and valid until the next Decode.
func (j *JSON) Decode(
	doc []byte,
	samples [][][]byte,
) (message int, ok bool, failures []Failure, err error) {
	if err := j.extract(doc); err != nil {
		return 0, false, nil, errors.Wrap(validate.ErrValidation, err.Error())
	}
	if message, ok, err = j.router.find(j.values[:j.ruleValues]); err != nil || !ok {
		return 0, false, nil, err
	}
	m := &j.messages[message]
	if j.failures = m.decode(samples[message], j.failures[:0]); len(j.failures) == 0 {
		return message, true, nil, nil
	}
	if len(j.messages) > 1 {
		for i := range j.failures {
			j.failures[i].Err = errors.Wrapf(j.failures[i].Err, "message %s", m.name)
		}
	}
	return message, true, j.failures, nil
}

// extract reads the value at each pointer of doc into j.values, reading a doc that is
// not JSON as a JSON string when j.bare is true.
func (j *JSON) extract(doc []byte) error {
	err := j.extractor.Extract(doc, j.values)
	if err == nil || !j.bare ||
		jsontext.Value(doc).IsValid(jsontext.AllowDuplicateNames(true)) {
		return err
	}
	if j.quoted, err = jsontext.AppendQuote(j.quoted[:0], doc); err != nil {
		return err
	}
	return j.extractor.Extract(j.quoted, j.values)
}

// absent reports whether raw, the value at the pointer of a field, is no value for a
// channel of data type dt: missing, null except on a JSON channel, or an empty string
// on a channel that cannot hold one. A string, bytes, or JSON channel holds one.
func absent(raw jsontext.Value, dt telem.DataType) bool {
	switch {
	case raw == nil:
		return true
	case dt == telem.JSONT:
		return false
	case raw.Kind() == 'n':
		return true
	case dt == telem.StringT, dt == telem.BytesT:
		return false
	}
	return string(raw) == `""`
}

// decode appends the sample of each field to samples, and each failed field to
// failures.
func (m *jsonMessage) decode(samples [][]byte, failures []Failure) []Failure {
	for i := range m.fields {
		f := &m.fields[i]
		var (
			err     error
			missing bool
		)
		if absent(m.values[i], f.dataType) {
			switch {
			case f.fallback != nil:
				samples[i] = append(samples[i], f.fallback...)
			default:
				missing = true
				err = errors.Wrapf(
					validate.ErrValidation, "no value at %s", f.pointer,
				)
			}
		} else {
			var out []byte
			if out, err = f.decode(samples[i], m.values[i]); err == nil {
				samples[i] = out
			}
		}
		if err != nil {
			failures = append(failures, Failure{
				Binding: i,
				Missing: missing,
				Err:     errors.Wrapf(err, "field %s", f.name),
			})
		}
	}
	return failures
}

// jsonText returns the exact bytes of text. It returns a validation error when text is
// not valid JSON.
func jsonText(text string) ([]byte, error) {
	if !jsontext.Value(text).IsValid() {
		return nil, errors.Wrap(validate.ErrValidation, "not valid JSON")
	}
	return []byte(text), nil
}
