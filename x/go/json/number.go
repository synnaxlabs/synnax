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
	"fmt"
	"math"
	"strconv"

	"github.com/synnaxlabs/x/errors"
	xmath "github.com/synnaxlabs/x/math"
	xstrconv "github.com/synnaxlabs/x/strconv"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

type numberKind uint8

const (
	intNumber numberKind = iota
	uintNumber
	floatNumber
)

// number is a sample or JSON number in the representation that loses no precision.
type number struct {
	kind numberKind
	i    int64
	u    uint64
	f    float64
	// fraction is true when the text of a float had a fraction that f may round away.
	fraction bool
	// outOfRange is true when the text of a float is an integer that fits neither an
	// int64 nor a uint64, even if f rounds into one of them.
	outOfRange bool
	// text is the JSON text a float was parsed from, so errors show what f rounds.
	text []byte
}

// parseNumber converts the text of a JSON number into an int64 or uint64 when it is an
// integer that fits, and a float64 otherwise.
func parseNumber(text []byte) (number, error) {
	t, ok := scanDecimal(text)
	if !ok {
		return number{}, invalidNumber(text)
	}
	d := t.decimal(0)
	// Integer text keeps its kind, and a negative zero with a point or an exponent
	// keeps its sign as a float.
	if !d.overflow && (t.integer || (!d.fraction && d.magnitude != 0)) {
		switch {
		case !d.negative && d.magnitude <= math.MaxInt64:
			return number{kind: intNumber, i: int64(d.magnitude)}, nil
		case !d.negative:
			return number{kind: uintNumber, u: d.magnitude}, nil
		case d.magnitude <= 1<<63:
			return number{
				kind: intNumber,
				i:    xmath.Reinterpret[int64](-d.magnitude),
			}, nil
		}
	}
	f, exact := t.float()
	if !exact {
		var err error
		if f, err = strconv.ParseFloat(string(text), 64); err != nil {
			return number{}, invalidNumber(text)
		}
	}
	return number{
		kind:       floatNumber,
		f:          f,
		fraction:   d.fraction,
		outOfRange: !d.fraction && d.magnitude != 0,
		text:       text,
	}, nil
}

// quotedSpace is the whitespace that parseQuoted and parseUnix trim from each end of
// their text.
const quotedSpace = " \t\n\v\f\r"

// parseQuoted parses text, the content of a JSON string, as C's strtod reads a whole
// string: a decimal or 0x hex number, inf, infinity, nan, or nan(chars) in any case,
// each with an optional sign. It also trims whitespace from each end. A hex integer
// that 64 bits hold stays exact.
func parseQuoted(text []byte) (number, error) {
	trimmed := bytes.Trim(text, quotedSpace)
	body, negative := trimmed, false
	if len(body) > 0 && (body[0] == '-' || body[0] == '+') {
		body, negative = body[1:], body[0] == '-'
	}
	switch {
	case bytes.EqualFold(body, []byte("inf")),
		bytes.EqualFold(body, []byte("infinity")):
		sign := 1
		if negative {
			sign = -1
		}
		return number{kind: floatNumber, f: math.Inf(sign), text: trimmed}, nil
	case isNaN(body):
		return number{kind: floatNumber, f: math.NaN(), text: trimmed}, nil
	case len(body) > 1 && body[0] == '0' && (body[1] == 'x' || body[1] == 'X'):
		return parseHex(trimmed, body[2:], negative)
	}
	return parseNumber(trimmed)
}

// isNaN reports whether text is nan or nan(chars) in any case, where chars are letters,
// digits, and underscores.
func isNaN(text []byte) bool {
	if len(text) < 3 || !bytes.EqualFold(text[:3], []byte("nan")) {
		return false
	}
	rest := text[3:]
	if len(rest) == 0 {
		return true
	}
	if len(rest) < 2 || rest[0] != '(' || rest[len(rest)-1] != ')' {
		return false
	}
	for _, c := range rest[1 : len(rest)-1] {
		if !isAlphanumeric(c) && c != '_' {
			return false
		}
	}
	return true
}

// parseHex parses digits, the text after the 0x of text, as strtod does: hex digits
// with an optional point, then an optional binary exponent after p.
func parseHex(text, digits []byte, negative bool) (number, error) {
	mantissa, exponent := digits, []byte(nil)
	if i := bytes.IndexAny(digits, "pP"); i >= 0 {
		if _, ok := parseExponent(digits[i+1:]); !ok {
			return number{}, invalidNumber(text)
		}
		mantissa, exponent = digits[:i], digits[i+1:]
	}
	whole, frac := mantissa, []byte(nil)
	point := bytes.IndexByte(mantissa, '.')
	if point >= 0 {
		whole, frac = mantissa[:point], mantissa[point+1:]
	}
	if len(whole)+len(frac) == 0 || !isHexDigits(whole) || !isHexDigits(frac) {
		return number{}, invalidNumber(text)
	}
	integer := point < 0 && exponent == nil
	if u, ok := hexMagnitude(whole); integer && ok {
		switch {
		case !negative && u <= math.MaxInt64:
			return number{kind: intNumber, i: int64(u)}, nil
		case !negative:
			return number{kind: uintNumber, u: u}, nil
		case u <= 1<<63:
			return number{kind: intNumber, i: xmath.Reinterpret[int64](-u)}, nil
		}
	}
	// strconv requires the binary exponent that strtod makes optional.
	s := string(text)
	if exponent == nil {
		s += "p0"
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return number{}, invalidNumber(text)
	}
	return number{kind: floatNumber, f: f, outOfRange: integer, text: text}, nil
}

// hexMagnitude returns the value of digits, hex digits. ok is false when the value does
// not fit a uint64.
func hexMagnitude(digits []byte) (u uint64, ok bool) {
	for _, c := range digits {
		if u > math.MaxUint64>>4 {
			return 0, false
		}
		u = u<<4 | uint64(hexValue(c))
	}
	return u, true
}

func isHexDigits(text []byte) bool {
	for _, c := range text {
		if (c < '0' || c > '9') && (c|0x20 < 'a' || c|0x20 > 'f') {
			return false
		}
	}
	return true
}

func hexValue(c byte) byte {
	if c <= '9' {
		return c - '0'
	}
	return (c | 0x20) - 'a' + 10
}

func isAlphanumeric(c byte) bool {
	return (c >= '0' && c <= '9') || (c|0x20 >= 'a' && c|0x20 <= 'z')
}

// ParsedNumber is a JSON number held without losing precision.
type ParsedNumber struct{ n number }

// ParseNumber parses the text of a JSON number. It returns an error wrapping
// validate.ErrValidation when text is not a number, or is past the range of a float64.
func ParseNumber(text []byte) (ParsedNumber, error) {
	n, err := parseNumber(text)
	if err != nil {
		return ParsedNumber{}, err
	}
	return ParsedNumber{n: n}, nil
}

// Int64 returns n when it is an integer that an int64 holds. ok is false otherwise.
func (n ParsedNumber) Int64() (v int64, ok bool) {
	switch {
	case n.n.kind == intNumber:
		return n.n.i, true
	case n.n.kind == uintNumber:
		if n.n.u > math.MaxInt64 {
			return 0, false
		}
		return int64(n.n.u), true
	case !n.n.integral() || !n.n.within(math.MinInt64, math.MaxInt64):
		return 0, false
	}
	return int64(n.n.f), true
}

// Uint64 returns n when it is an integer that a uint64 holds. ok is false otherwise.
func (n ParsedNumber) Uint64() (v uint64, ok bool) {
	if !n.n.integral() || !n.n.within(0, math.MaxUint64) {
		return 0, false
	}
	return n.n.bits(), true
}

// Float64 returns the float64 nearest to n.
func (n ParsedNumber) Float64() float64 { return n.n.float() }

// ParseFloat64 parses text, which ParseNumber accepts, as the nearest float64. Unlike
// ParseNumber, it keeps the sign of an integer negative zero. It returns an error
// wrapping validate.ErrValidation when text is not a decimal number, or is past the
// range of a float64.
func ParseFloat64(text []byte) (float64, error) {
	t, ok := scanDecimal(text)
	if !ok {
		return 0, invalidNumber(text)
	}
	if f, exact := t.float(); exact {
		return f, nil
	}
	f, err := strconv.ParseFloat(string(text), 64)
	if err != nil {
		return 0, invalidNumber(text)
	}
	return f, nil
}

func invalidNumber(text []byte) error {
	return errors.Wrapf(validate.ErrValidation, "invalid number %q", text)
}

// decimal is the magnitude of a decimal number times a power of ten, truncated toward
// zero.
type decimal struct {
	magnitude uint64
	negative  bool
	// fraction is true when the truncation dropped a digit other than zero.
	fraction bool
	// overflow is true when the magnitude does not fit a uint64.
	overflow bool
}

// maxExponent bounds the exponent of a number. A number with a larger one is not valid,
// as it overflows or truncates to zero.
const maxExponent = 1 << 20

// float32Overflow is the least magnitude that rounds to infinity as a float32: halfway
// from the largest float32 to the next power of two.
const float32Overflow = 0x1.ffffffp127

// parseDecimal returns the decimal number text times 10^scale. ok is false when text is
// not a decimal number.
func parseDecimal(text []byte, scale int) (d decimal, ok bool) {
	t, ok := scanDecimal(text)
	if !ok {
		return decimal{}, false
	}
	return t.decimal(scale), true
}

// decimalText is the parts of the text of a decimal number: an optional sign, whole,
// an optional point and frac, and an optional exponent.
type decimalText struct {
	negative    bool
	whole, frac []byte
	exp         int
	// integer is true when the text has no point and no exponent.
	integer bool
}

// scanDecimal splits text into the parts of a decimal number. ok is false when text is
// not a decimal number.
func scanDecimal(text []byte) (t decimalText, ok bool) {
	i := 0
	if i < len(text) && (text[i] == '-' || text[i] == '+') {
		t.negative = text[i] == '-'
		i++
	}
	start := i
	for i < len(text) && isDigit(text[i]) {
		i++
	}
	t.whole, t.integer = text[start:i], true
	if i < len(text) && text[i] == '.' {
		i++
		start = i
		for i < len(text) && isDigit(text[i]) {
			i++
		}
		t.frac, t.integer = text[start:i], false
	}
	if len(t.whole)+len(t.frac) == 0 {
		return decimalText{}, false
	}
	if i < len(text) && (text[i] == 'e' || text[i] == 'E') {
		if t.exp, ok = parseExponent(text[i+1:]); !ok {
			return decimalText{}, false
		}
		t.integer, i = false, len(text)
	}
	return t, i == len(text)
}

// decimal returns the number of t times 10^scale.
func (t decimalText) decimal(scale int) (d decimal) {
	d.negative = t.negative
	// The value is the digits of whole and frac times 10^shift.
	shift := t.exp + scale - len(t.frac)
	count := len(t.whole) + len(t.frac)
	for i := range count {
		var c byte
		if i < len(t.whole) {
			c = t.whole[i] - '0'
		} else {
			c = t.frac[i-len(t.whole)] - '0'
		}
		if i >= count+shift {
			d.fraction = d.fraction || c != 0
			continue
		}
		if d.magnitude > (math.MaxUint64-uint64(c))/10 {
			d.overflow = true
			return d
		}
		d.magnitude = d.magnitude*10 + uint64(c)
	}
	for i := 0; d.magnitude != 0 && i < shift; i++ {
		if d.magnitude > math.MaxUint64/10 {
			d.overflow = true
			return d
		}
		d.magnitude *= 10
	}
	return d
}

// exactPowers holds each power of ten that a float64 holds exactly.
var exactPowers = [...]float64{
	1e0, 1e1, 1e2, 1e3, 1e4, 1e5, 1e6, 1e7, 1e8, 1e9, 1e10, 1e11,
	1e12, 1e13, 1e14, 1e15, 1e16, 1e17, 1e18, 1e19, 1e20, 1e21, 1e22,
}

// float returns the float64 nearest to t. exact is false when t has more digits or a
// larger exponent than one float64 operation rounds correctly, and then f is zero.
func (t decimalText) float() (f float64, exact bool) {
	var m uint64
	digits := 0
	for _, part := range [...][]byte{t.whole, t.frac} {
		for _, c := range part {
			if m == 0 && c == '0' {
				continue
			}
			if digits == 19 {
				return 0, false
			}
			m, digits = m*10+uint64(c-'0'), digits+1
		}
	}
	e := t.exp - len(t.frac)
	switch {
	case m > 1<<53:
		return 0, false
	case m == 0:
	case e < -len(exactPowers)+1 || e >= len(exactPowers):
		return 0, false
	case e < 0:
		f = float64(m) / exactPowers[-e]
	default:
		f = float64(m) * exactPowers[e]
	}
	if t.negative {
		f = -f
	}
	return f, true
}

// parseExponent parses the signed decimal exponent of a number. ok is false when the
// exponent is not valid or is past ±maxExponent.
func parseExponent(text []byte) (e int, ok bool) {
	negative := false
	if len(text) > 0 && (text[0] == '-' || text[0] == '+') {
		negative, text = text[0] == '-', text[1:]
	}
	if len(text) == 0 || !isDigits(text) {
		return 0, false
	}
	for _, c := range text {
		if e = e*10 + int(c-'0'); e > maxExponent {
			return 0, false
		}
	}
	if negative {
		return -e, true
	}
	return e, true
}

func isDigits(text []byte) bool {
	for _, c := range text {
		if !isDigit(c) {
			return false
		}
	}
	return true
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func (n number) float() float64 {
	switch n.kind {
	case intNumber:
		return float64(n.i)
	case uintNumber:
		return float64(n.u)
	case floatNumber:
		return n.f
	default:
		panic(fmt.Sprintf("json: invalid number kind %d", n.kind))
	}
}

// appendText appends n as text: NaN, Infinity, or -Infinity when it is not finite.
func (n number) appendText(dst []byte) []byte {
	switch n.kind {
	case intNumber:
		return strconv.AppendInt(dst, n.i, 10)
	case uintNumber:
		return strconv.AppendUint(dst, n.u, 10)
	case floatNumber:
		return xstrconv.AppendFloat(dst, n.f, 64)
	default:
		panic(fmt.Sprintf("json: invalid number kind %d", n.kind))
	}
}

func (n number) String() string {
	if n.text != nil {
		return string(n.text)
	}
	return string(n.appendText(nil))
}

// bits returns n as a two's complement integer. Its low bytes are the encoding of n in
// any integer type n fits in, so check fits first.
func (n number) bits() uint64 {
	switch n.kind {
	case intNumber:
		return xmath.Reinterpret[uint64](n.i)
	case uintNumber:
		return n.u
	case floatNumber:
		if n.f < 0 {
			return xmath.Reinterpret[uint64](int64(n.f))
		}
		return uint64(n.f)
	default:
		panic(fmt.Sprintf("json: invalid number kind %d", n.kind))
	}
}

// integerBounds returns the range of the integer data type dt. ok is false when dt is
// not an integer type.
func integerBounds(dt telem.DataType) (lo int64, hi uint64, ok bool) {
	switch dt {
	case telem.Int8T:
		return math.MinInt8, math.MaxInt8, true
	case telem.Int16T:
		return math.MinInt16, math.MaxInt16, true
	case telem.Int32T:
		return math.MinInt32, math.MaxInt32, true
	case telem.Int64T:
		return math.MinInt64, math.MaxInt64, true
	case telem.Uint8T:
		return 0, math.MaxUint8, true
	case telem.Uint16T:
		return 0, math.MaxUint16, true
	case telem.Uint32T:
		return 0, math.MaxUint32, true
	case telem.Uint64T:
		return 0, math.MaxUint64, true
	case telem.Float32T, telem.Float64T, telem.TimestampT,
		telem.UUIDT, telem.StringT, telem.BytesT, telem.JSONT, telem.BooleanT,
		telem.VideoT:
		fallthrough
	default:
		return 0, 0, false
	}
}

// checkFits returns an error wrapping validate.ErrValidation when n does not convert
// into dt without wrapping, truncating, or overflowing to infinity.
func checkFits(n number, dt telem.DataType) error {
	if n.kind == floatNumber && dt == telem.Float32T && !math.IsInf(n.f, 0) &&
		math.Abs(n.f) >= float32Overflow {
		return errors.Wrapf(validate.ErrValidation, "%s overflows %s", n, dt)
	}
	lo, hi, ok := integerBounds(dt)
	if !ok {
		return nil
	}
	if !n.integral() {
		return errors.Wrapf(validate.ErrValidation, "%s is not an integer", n)
	}
	if !n.within(lo, hi) {
		return errors.Wrapf(validate.ErrValidation, "%s is out of range for %s", n, dt)
	}
	return nil
}

func (n number) integral() bool {
	return n.kind != floatNumber || (!n.fraction && n.f == math.Trunc(n.f))
}

// within reports whether n, an integer, lies in [lo, hi].
func (n number) within(lo int64, hi uint64) bool {
	switch n.kind {
	case intNumber:
		return n.i >= lo && (n.i < 0 || uint64(n.i) <= hi)
	case uintNumber:
		return n.u <= hi
	case floatNumber:
		// float64(hi)+1 rounds to the first value past hi for every integer type.
		return !n.outOfRange && n.f >= float64(lo) && n.f < float64(hi)+1
	default:
		panic(fmt.Sprintf("json: invalid number kind %d", n.kind))
	}
}

// int64Times returns n times factor, which is positive, truncated toward zero. ok is
// false when an int64 does not hold the result.
func (n number) int64Times(factor int64) (product int64, ok bool) {
	switch n.kind {
	case intNumber:
		if n.i > math.MaxInt64/factor || n.i < math.MinInt64/factor {
			return 0, false
		}
		return n.i * factor, true
	case uintNumber:
		if n.u > math.MaxInt64 {
			return 0, false
		}
		i := int64(n.u)
		if i > math.MaxInt64/factor {
			return 0, false
		}
		return i * factor, true
	case floatNumber:
		f := n.f * float64(factor)
		if n.outOfRange || !(f >= -0x1p63 && f < 0x1p63) {
			return 0, false
		}
		return int64(f), true
	default:
		panic(fmt.Sprintf("json: invalid number kind %d", n.kind))
	}
}

// appendNumber appends n as a sample of dt, which must be numeric or boolean. Check
// that n fits dt first.
func appendNumber(dst []byte, dt telem.DataType, n number) []byte {
	order := telem.ByteOrder
	switch dt {
	case telem.Float64T:
		return order.AppendUint64(dst, math.Float64bits(n.float()))
	case telem.Float32T:
		return order.AppendUint32(dst, math.Float32bits(float32(n.float())))
	case telem.BooleanT:
		if n.float() != 0 {
			return append(dst, 1)
		}
		return append(dst, 0)
	case telem.Int64T, telem.Int32T, telem.Int16T, telem.Int8T,
		telem.Uint64T, telem.Uint32T, telem.Uint16T, telem.Uint8T:
		end := len(dst) + int(dt.Density())
		return order.AppendUint64(dst, n.bits())[:end]
	case telem.TimestampT, telem.UUIDT, telem.StringT, telem.BytesT,
		telem.JSONT, telem.VideoT:
		fallthrough
	default:
		panic(fmt.Sprintf("json: %q does not hold numbers", dt))
	}
}

// sampleNumber reads sample, a sample of the numeric or boolean data type dt.
func sampleNumber(dt telem.DataType, sample []byte) number {
	order := telem.ByteOrder
	switch dt {
	case telem.Float64T:
		return number{kind: floatNumber, f: math.Float64frombits(order.Uint64(sample))}
	case telem.Float32T:
		f := float64(math.Float32frombits(order.Uint32(sample)))
		return number{kind: floatNumber, f: f}
	case telem.Int64T:
		return number{
			kind: intNumber,
			i:    xmath.Reinterpret[int64](order.Uint64(sample)),
		}
	case telem.Int32T:
		return number{
			kind: intNumber,
			i:    int64(xmath.Reinterpret[int32](order.Uint32(sample))),
		}
	case telem.Int16T:
		return number{
			kind: intNumber,
			i:    int64(xmath.Reinterpret[int16](order.Uint16(sample))),
		}
	case telem.Int8T:
		return number{kind: intNumber, i: int64(xmath.Reinterpret[int8](sample[0]))}
	case telem.Uint64T:
		return number{kind: uintNumber, u: order.Uint64(sample)}
	case telem.Uint32T:
		return number{kind: uintNumber, u: uint64(order.Uint32(sample))}
	case telem.Uint16T:
		return number{kind: uintNumber, u: uint64(order.Uint16(sample))}
	case telem.Uint8T:
		return number{kind: uintNumber, u: uint64(sample[0])}
	case telem.BooleanT:
		n := number{kind: intNumber}
		if sample[0] != 0 {
			n.i = 1
		}
		return n
	case telem.TimestampT, telem.UUIDT, telem.StringT, telem.BytesT,
		telem.JSONT, telem.VideoT:
		fallthrough
	default:
		panic(fmt.Sprintf("json: %q does not hold numbers", dt))
	}
}

// AppendFloat appends v to dst as a JSON number in the shortest form that round trips.
// It returns an error wrapping validate.ErrValidation when v is NaN or infinite.
func AppendFloat(dst []byte, v float64) ([]byte, error) {
	return appendJSONNumber(dst, number{kind: floatNumber, f: v})
}

// appendJSONNumber appends n as a JSON number. A float takes the shortest form that
// round trips, and integers stay exact.
func appendJSONNumber(dst []byte, n number) ([]byte, error) {
	if n.kind != floatNumber {
		return n.appendText(dst), nil
	}
	if err := checkFinite(n); err != nil {
		return nil, err
	}
	return xstrconv.AppendFloat(dst, n.f, 64), nil
}

// checkFinite returns an error wrapping validate.ErrValidation when n is NaN or
// infinite, which no JSON number holds.
func checkFinite(n number) error {
	if n.kind == floatNumber && !xmath.Finite(n.f) {
		return errors.Wrapf(validate.ErrValidation, "%s is not a JSON number", n)
	}
	return nil
}

// numeric reports whether dt holds numbers: an integer, float, or boolean type.
func numeric(dt telem.DataType) bool {
	switch dt {
	case telem.Float64T, telem.Float32T, telem.BooleanT,
		telem.Int64T, telem.Int32T, telem.Int16T, telem.Int8T,
		telem.Uint64T, telem.Uint32T, telem.Uint16T, telem.Uint8T:
		return true
	case telem.TimestampT, telem.UUIDT, telem.StringT, telem.BytesT,
		telem.JSONT, telem.VideoT:
		fallthrough
	default:
		return false
	}
}
