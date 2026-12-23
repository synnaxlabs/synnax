// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package json

import (
	"bytes"
	"encoding"
	"encoding/base64"
	"encoding/json/jsontext"
	"fmt"
	"math"
	"strconv"
	"uuid"

	"github.com/synnaxlabs/x/errors"
	xmath "github.com/synnaxlabs/x/math"
	"github.com/synnaxlabs/x/payload"
	xstrconv "github.com/synnaxlabs/x/strconv"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// Type is the JSON type that a sample converts to.
type Type uint8

const (
	// Number is a JSON number.
	Number Type = iota
	// String is a JSON string.
	String
	// Boolean is a JSON boolean.
	Boolean
)

// parseType parses the config form of a Type: "number", "string", or "boolean". It
// returns an error wrapping validate.ErrValidation for any other text.
func parseType(text string) (Type, error) {
	switch text {
	case "number":
		return Number, nil
	case "string":
		return String, nil
	case "boolean":
		return Boolean, nil
	}
	return Number, errors.Wrapf(
		validate.ErrValidation,
		`unknown JSON type %q: expected "number", "string", or "boolean"`,
		text,
	)
}

// String implements fmt.Stringer.
func (t Type) String() string {
	switch t {
	case String:
		return "string"
	case Boolean:
		return "boolean"
	case Number:
		return "number"
	default:
		panic(fmt.Sprintf("json: invalid type %d", t))
	}
}

var _ encoding.TextMarshaler = Type(0)

// MarshalText implements encoding.TextMarshaler.
func (t Type) MarshalText() ([]byte, error) { return []byte(t.String()), nil }

// UnmarshalText implements encoding.TextUnmarshaler.
func (t *Type) UnmarshalText(text []byte) (err error) {
	*t, err = parseType(string(text))
	return err
}

// Enum pairs a JSON string label with one sample. A numeric or boolean sample converts
// to an integer or boolean data type that holds it exactly, or to the nearest value of
// a float data type, failing past its range. A string sample converts only to a
// string.
type Enum struct {
	label    string
	dataType telem.DataType
	// sample has no length prefix.
	sample []byte
}

// NewEnum returns an Enum that labels v.
func NewEnum[T telem.Sample](label string, v T) Enum {
	s := telem.NewSeriesV(v)
	sample := s.Data
	if s.DataType.IsVariable() {
		sample, _ = telem.UnmarshalVariableSample(s.Data)
	}
	return Enum{label: label, dataType: s.DataType, sample: sample}
}

func encodeEnums(enums []Enum, dt telem.DataType) ([]Enum, error) {
	out := make([]Enum, len(enums))
	for i, en := range enums {
		sample, err := encodeEnum(en, dt)
		if err != nil {
			return nil, errors.Wrapf(err, "enum label %q", en.label)
		}
		out[i] = Enum{label: en.label, dataType: dt, sample: sample}
	}
	return out, nil
}

func encodeEnum(en Enum, dt telem.DataType) ([]byte, error) {
	from := en.dataType
	switch {
	case dt == telem.StringT && from == telem.StringT:
		return en.sample, nil
	case numeric(dt) && numeric(from):
		n := sampleNumber(from, en.sample)
		if err := checkFits(n, dt); err != nil {
			return nil, err
		}
		if f := n.float(); dt == telem.BooleanT && f != 0 && f != 1 {
			return nil, errors.Wrapf(validate.ErrValidation, "%s is not a boolean", n)
		}
		return appendNumber(nil, dt, n), nil
	default:
		return nil, errors.Wrapf(
			validate.ErrValidation, "a %s value does not convert to %s", from, dt,
		)
	}
}

// Field is how the values at one place in a JSON document convert to and from samples.
type Field struct {
	// DataType is the data type of the samples.
	DataType telem.DataType
	// TimeFormat encodes timestamp samples. A Decoder and an Encoder of a timestamp
	// data type need one.
	TimeFormat payload.TimeFormat
	// Type is the JSON type an Encoder writes a sample as. Timestamp samples take
	// TimeFormat instead.
	Type Type
	// Enums label the samples of a numeric, boolean, or string data type. A Decoder
	// reads a label as its sample. An Encoder writes a sample as the label of the first
	// entry that matches it, whatever the Type. Floats match by value, and a NaN entry
	// matches any NaN.
	Enums []Enum
	// Range is an optional integer data type. When set, a Decoder rejects a JSON number
	// that Range does not hold exactly, such as 1.5 or -1 for Uint64T.
	Range *telem.DataType
}

// variablePrefix is the size of the length prefix of a variable-density sample.
const variablePrefix = 4

// strictBase64 rejects base64 with padding bits that are not zero. It still skips line
// breaks.
var strictBase64 = base64.StdEncoding.Strict()

// rejectDuplicateNames overrides the leniency of jsontext.Value.Compact.
var rejectDuplicateNames = []jsontext.Options{jsontext.AllowDuplicateNames(false)}

// Decoder converts the JSON values of a Field into samples without allocating. It is
// not safe for concurrent use.
type Decoder struct {
	field      Field
	timeFormat timeFormat
	enums      []Enum
	// text is scratch space for a string that is not stored as text.
	text []byte
}

// NewDecoder returns a Decoder for f. It returns an error wrapping
// validate.ErrValidation when no JSON value converts to f.DataType, an enum value does
// not convert to it, f.Range is not an integer data type, or a timestamp f has no
// valid TimeFormat.
func NewDecoder(f Field) (*Decoder, error) {
	switch dt := f.DataType; {
	case dt == telem.TimestampT, dt == telem.StringT, dt == telem.JSONT,
		dt == telem.UUIDT, dt == telem.BytesT, numeric(dt):
	default:
		return nil, errors.Wrapf(
			validate.ErrValidation, "cannot convert a JSON value to %s", dt,
		)
	}
	if f.Range != nil {
		if _, _, ok := integerBounds(*f.Range); !ok {
			return nil, errors.Wrapf(
				validate.ErrValidation,
				"range %s is not an integer data type",
				*f.Range,
			)
		}
	}
	format, err := timeFormatOfField(f)
	if err != nil {
		return nil, err
	}
	enums, err := encodeEnums(f.Enums, f.DataType)
	if err != nil {
		return nil, err
	}
	return &Decoder{field: f, timeFormat: format, enums: enums}, nil
}

// Append appends the sample of raw, one JSON value, to dst. A variable-density sample
// starts with its length.
//   - A timestamp takes a string in ISO8601 format. A Unix format takes a number, or a
//     string that C's strtod reads whole as one after trimming whitespace from each
//     end, and drops what is below a nanosecond.
//   - A string takes a string, or the label of an enum. Any other value writes its
//     JSON text, as for JSON. JSON takes any value, compacted but spelled as raw.
//   - A UUID takes its string form.
//   - Bytes take a string of standard, padded base64.
//   - A numeric or boolean sample takes a number that it can hold exactly, a boolean
//     as 0 or 1, the label of an enum, or a string that C's strtod reads whole as such
//     a number, after trimming whitespace from each end.
//
// When raw does not convert, Append returns an error wrapping validate.ErrValidation.
func (d *Decoder) Append(dst []byte, raw jsontext.Value) ([]byte, error) {
	switch d.field.DataType {
	case telem.TimestampT:
		ts, err := d.timeStamp(raw)
		if err != nil {
			return nil, err
		}
		return telem.ByteOrder.AppendUint64(dst, xmath.Reinterpret[uint64](ts)), nil
	case telem.StringT:
		return d.appendString(dst, raw)
	case telem.JSONT:
		return appendJSON(dst, raw)
	case telem.UUIDT:
		return d.appendUUID(dst, raw)
	case telem.BytesT:
		return d.appendBytes(dst, raw)
	case telem.Float64T, telem.Float32T, telem.BooleanT,
		telem.Int64T, telem.Int32T, telem.Int16T, telem.Int8T,
		telem.Uint64T, telem.Uint32T, telem.Uint16T, telem.Uint8T:
		return d.appendNumeric(dst, raw)
	case telem.VideoT:
		fallthrough
	default:
		panic(fmt.Sprintf("json: no decoder for data type %q", d.field.DataType))
	}
}

func (d *Decoder) appendString(dst []byte, raw jsontext.Value) ([]byte, error) {
	if raw.Kind() != '"' {
		return appendJSON(dst, raw)
	}
	if len(d.enums) > 0 {
		if err := d.unquote(raw); err != nil {
			return nil, err
		}
		if sample, ok := d.enum(); ok {
			n, err := xmath.Narrow[uint32](len(sample))
			if err != nil {
				return nil, err
			}
			dst = telem.ByteOrder.AppendUint32(dst, n)
			return append(dst, sample...), nil
		}
	}
	start := len(dst)
	dst = append(dst, make([]byte, variablePrefix)...)
	var err error
	if dst, err = jsontext.AppendUnquote(dst, raw); err != nil {
		return nil, errors.Wrap(validate.ErrValidation, err.Error())
	}
	return endVariable(dst, start), nil
}

func appendJSON(dst []byte, raw jsontext.Value) ([]byte, error) {
	start := len(dst)
	dst = append(dst, make([]byte, variablePrefix)...)
	dst = append(dst, raw...)
	if kind := raw.Kind(); kind == '{' || kind == '[' {
		v := jsontext.Value(dst[start+variablePrefix:])
		if err := v.Compact(rejectDuplicateNames...); err != nil {
			return nil, errors.Wrap(validate.ErrValidation, err.Error())
		}
		dst = dst[:start+variablePrefix+len(v)]
	}
	return endVariable(dst, start), nil
}

func (d *Decoder) appendUUID(dst []byte, raw jsontext.Value) ([]byte, error) {
	if raw.Kind() != '"' {
		return nil, errors.Wrapf(
			validate.ErrValidation,
			"expected a UUID string, got %s",
			kindName(raw),
		)
	}
	if err := d.unquote(raw); err != nil {
		return nil, err
	}
	var id uuid.UUID
	if err := id.UnmarshalText(d.text); err != nil {
		return nil, errors.Wrapf(validate.ErrValidation, "invalid UUID %q", d.text)
	}
	return append(dst, id[:]...), nil
}

func (d *Decoder) appendBytes(dst []byte, raw jsontext.Value) ([]byte, error) {
	if raw.Kind() != '"' {
		return nil, errors.Wrapf(
			validate.ErrValidation,
			"expected a base64 string, got %s",
			kindName(raw),
		)
	}
	if err := d.unquote(raw); err != nil {
		return nil, err
	}
	start := len(dst)
	dst, err := appendBase64(append(dst, make([]byte, variablePrefix)...), d.text)
	if err != nil {
		return nil, err
	}
	return endVariable(dst, start), nil
}

// DecodeBase64 returns the bytes of text. It returns a validation error unless text is
// standard, padded base64 with zero padding bits and no line break.
func DecodeBase64(text string) ([]byte, error) {
	return appendBase64(nil, []byte(text))
}

func appendBase64(dst, text []byte) ([]byte, error) {
	if bytes.ContainsAny(text, "\r\n") {
		return nil, errors.Wrap(
			validate.ErrValidation, "base64 must not hold a line break",
		)
	}
	dst, err := strictBase64.AppendDecode(dst, text)
	if err != nil {
		return nil, errors.Wrap(validate.ErrValidation, "not canonical base64")
	}
	return dst, nil
}

func (d *Decoder) appendNumeric(dst []byte, raw jsontext.Value) ([]byte, error) {
	var (
		n   number
		err error
	)
	if raw.Kind() == '"' {
		if err = d.unquote(raw); err != nil {
			return nil, err
		}
		if sample, ok := d.enum(); ok {
			return append(dst, sample...), nil
		}
		if n, err = parseQuoted(d.text); err != nil && len(d.enums) > 0 {
			return nil, errors.Wrapf(
				validate.ErrValidation, "unknown enum label %q", d.text,
			)
		}
	} else {
		n, err = d.number(raw)
	}
	if err != nil {
		return nil, err
	}
	return d.appendNumber(dst, n)
}

// Labeled reports whether raw is a JSON string that is the label of an enum of the
// field.
func (d *Decoder) Labeled(raw jsontext.Value) bool {
	if len(d.enums) == 0 || raw.Kind() != '"' || d.unquote(raw) != nil {
		return false
	}
	_, ok := d.enum()
	return ok
}

// AppendFloat appends the sample of v to dst, as Append does for a JSON number equal to
// v. A float data type takes any float, NaN and infinity included. It returns an error
// wrapping validate.ErrValidation when the data type is not numeric or v does not
// convert to it.
func (d *Decoder) AppendFloat(dst []byte, v float64) ([]byte, error) {
	n := number{kind: floatNumber, f: v}
	if dt := d.field.DataType; !numeric(dt) {
		return nil, errors.Wrapf(
			validate.ErrValidation, "cannot convert a float to %s", dt,
		)
	}
	return d.appendNumber(dst, n)
}

func (d *Decoder) appendNumber(dst []byte, n number) ([]byte, error) {
	if d.field.Range != nil {
		if err := checkFits(n, *d.field.Range); err != nil {
			return nil, err
		}
	}
	if err := checkFits(n, d.field.DataType); err != nil {
		return nil, err
	}
	return appendNumber(dst, d.field.DataType, n), nil
}

func endVariable(dst []byte, start int) []byte {
	size := len(dst) - start - variablePrefix
	telem.ByteOrder.PutUint32(dst[start:], xmath.MustNarrow[uint32](size))
	return dst
}

func (d *Decoder) number(raw jsontext.Value) (number, error) {
	switch raw.Kind() {
	case 't':
		return number{kind: intNumber, i: 1}, nil
	case 'f':
		return number{kind: intNumber}, nil
	case '0':
		return parseNumber(raw)
	default:
		return number{}, errors.Wrapf(
			validate.ErrValidation,
			"expected a number or boolean, got %s",
			kindName(raw),
		)
	}
}

func (d *Decoder) enum() ([]byte, bool) {
	for _, e := range d.enums {
		if e.label == string(d.text) {
			return e.sample, true
		}
	}
	return nil, false
}

func (d *Decoder) timeStamp(raw jsontext.Value) (telem.TimeStamp, error) {
	format := d.timeFormat
	if format == iso8601 {
		if raw.Kind() != '"' {
			return 0, errors.Wrapf(
				validate.ErrValidation,
				"expected an ISO 8601 string, got %s",
				kindName(raw),
			)
		}
		if err := d.unquote(raw); err != nil {
			return 0, err
		}
		return parseISO8601(d.text)
	}
	switch raw.Kind() {
	case '0':
		return parseUnix(raw, format)
	case '"':
		if err := d.unquote(raw); err != nil {
			return 0, err
		}
		return parseUnix(d.text, format)
	default:
		return 0, errors.Wrapf(
			validate.ErrValidation, "expected a number, got %s", kindName(raw),
		)
	}
}

func (d *Decoder) unquote(raw jsontext.Value) error {
	var err error
	if d.text, err = jsontext.AppendUnquote(d.text[:0], raw); err != nil {
		return errors.Wrap(validate.ErrValidation, err.Error())
	}
	return nil
}

func kindName(raw jsontext.Value) string {
	switch raw.Kind() {
	case '"':
		return "a string"
	case '0':
		return "a number"
	case 't', 'f':
		return "a boolean"
	case 'n':
		return "null"
	case '{':
		return "an object"
	default:
		return "an array"
	}
}

// Encoder converts the samples of a Field into JSON values without allocating. It is
// safe for concurrent use.
type Encoder struct {
	field      Field
	timeFormat timeFormat
	// enums hold each label as a JSON string.
	enums []Enum
}

// NewEncoder returns an Encoder for f. It returns an error wrapping
// validate.ErrValidation when no JSON value holds a sample of f.DataType, f.Type cannot
// hold one, an enum value does not convert to f.DataType, or a timestamp f has no valid
// TimeFormat.
func NewEncoder(f Field) (*Encoder, error) {
	dt := f.DataType
	if dt == telem.VideoT {
		return nil, errors.Wrapf(
			validate.ErrValidation, "cannot convert %s to a JSON value", dt,
		)
	}
	if dt != telem.TimestampT && !numeric(dt) && f.Type != String {
		return nil, errors.Wrapf(
			validate.ErrValidation, "data type %s only serializes as a string", dt,
		)
	}
	enums, err := encodeEnums(f.Enums, dt)
	if err != nil {
		return nil, err
	}
	for i := range enums {
		label := enums[i].label
		quoted, err := jsontext.AppendQuote(nil, label)
		if err != nil {
			return nil, errors.Wrapf(validate.ErrValidation, "enum label %q", label)
		}
		enums[i].label = string(quoted)
	}
	format, err := timeFormatOfField(f)
	if err != nil {
		return nil, err
	}
	return &Encoder{field: f, timeFormat: format, enums: enums}, nil
}

// Append appends the JSON value of sample to dst. A variable-density sample is its data
// alone, without a length. Bytes are standard, padded base64. A sample that matches no
// enum and is a NaN or infinite number writes as NaN, Infinity, or -Infinity when Type
// is String. It returns an error wrapping validate.ErrValidation when sample has no
// JSON value: a NaN or infinite number, or a NaN boolean.
func (e *Encoder) Append(dst, sample []byte) ([]byte, error) {
	dt := e.field.DataType
	for _, en := range e.enums {
		if matches(dt, en.sample, sample) {
			return append(dst, en.label...), nil
		}
	}
	switch {
	case dt == telem.TimestampT:
		ts := xmath.Reinterpret[telem.TimeStamp](telem.ByteOrder.Uint64(sample))
		return appendTimeStamp(dst, ts, e.timeFormat), nil
	case dt == telem.UUIDT:
		dst = append(dst, '"')
		var err error
		if dst, err = uuid.UUID(sample).AppendText(dst); err != nil {
			return nil, err
		}
		return append(dst, '"'), nil
	case dt == telem.BytesT:
		dst = base64.StdEncoding.AppendEncode(append(dst, '"'), sample)
		return append(dst, '"'), nil
	case !numeric(dt):
		return jsontext.AppendQuote(dst, sample)
	}
	n := sampleNumber(dt, sample)
	switch e.field.Type {
	case Boolean:
		if n.kind == floatNumber && math.IsNaN(n.f) {
			return nil, errors.Wrap(validate.ErrValidation, "NaN is not a JSON boolean")
		}
		return strconv.AppendBool(dst, n.float() != 0), nil
	case String:
		dst = append(dst, '"')
		if dt == telem.Float32T {
			dst = xstrconv.AppendFloat(dst, n.f, 32)
		} else {
			dst = n.appendText(dst)
		}
		return append(dst, '"'), nil
	case Number:
		return appendJSONNumber(dst, n)
	default:
		panic(fmt.Sprintf("json: invalid type %d", e.field.Type))
	}
}

// Number returns sample as a number. ok is false when sample matches an enum, whose
// label Append writes instead. It returns an error wrapping validate.ErrValidation when
// sample is NaN or infinite. It panics when the data type of the field does not hold
// numbers.
func (e *Encoder) Number(sample []byte) (n ParsedNumber, ok bool, err error) {
	dt := e.field.DataType
	for _, en := range e.enums {
		if matches(dt, en.sample, sample) {
			return ParsedNumber{}, false, nil
		}
	}
	v := sampleNumber(dt, sample)
	if err = checkFinite(v); err != nil {
		return ParsedNumber{}, false, err
	}
	return ParsedNumber{n: v}, true, nil
}

// matches reports whether a and b, samples of dt, are equal. Floats are equal by value,
// and any two NaNs are equal.
func matches(dt telem.DataType, a, b []byte) bool {
	switch dt {
	case telem.Float64T, telem.Float32T:
		x, y := sampleNumber(dt, a).f, sampleNumber(dt, b).f
		return x == y || (math.IsNaN(x) && math.IsNaN(y))
	case telem.BooleanT:
		return (a[0] != 0) == (b[0] != 0)
	case telem.Int64T, telem.Int32T, telem.Int16T, telem.Int8T,
		telem.Uint64T, telem.Uint32T, telem.Uint16T, telem.Uint8T, telem.TimestampT,
		telem.UUIDT, telem.StringT, telem.BytesT, telem.JSONT:
		return bytes.Equal(a, b)
	case telem.VideoT:
		fallthrough
	default:
		panic(fmt.Sprintf("json: invalid data type %q", dt))
	}
}
