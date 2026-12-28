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
	"encoding/json/jsontext"
	"maps"
	"strconv"

	xjson "github.com/synnaxlabs/x/json"
)

// Unclaimed reports whether p has no identifier, prefix, or match rule, so a reader
// takes its message for each payload that no other message claims.
func Unclaimed(p Payload) bool {
	switch p := p.Variant.(type) {
	case BinaryPayload:
		return p.Identifier == nil
	case TextPayload:
		return p.Prefix == ""
	case JSONPayload:
		return p.Match == nil
	}
	return false
}

// JSONClaims maps the values that the value rules of JSON matches meet to their
// messages. An integer rule also meets the float that it rounds to.
type JSONClaims struct {
	strings  map[string]int
	booleans map[bool]int
	integers map[integer]int
	floats   map[float64]int
	// rounded holds an integer rule for each float that one rounds to.
	rounded map[float64]integer
}

// integer is the value of an integer or unsigned match rule.
type integer struct {
	// bits holds the value in two's complement.
	bits     uint64
	negative bool
}

func signedInteger(v int64) integer { return integer{bits: uint64(v), negative: v < 0} }

func (k integer) float() float64 {
	if k.negative {
		return float64(int64(k.bits))
	}
	return float64(k.bits)
}

func (k integer) String() string {
	if k.negative {
		return strconv.FormatInt(int64(k.bits), 10)
	}
	return strconv.FormatUint(k.bits, 10)
}

// NewJSONClaims returns claims that hold no value.
func NewJSONClaims() *JSONClaims {
	return &JSONClaims{
		strings:  make(map[string]int),
		booleans: make(map[bool]int),
		integers: make(map[integer]int),
		floats:   make(map[float64]int),
		rounded:  make(map[float64]integer),
	}
}

// Claim maps the value that match meets to message. It returns the message that already
// meets the value, or -1, and the value as text. typed is false when match is not a
// value rule.
func (c *JSONClaims) Claim(
	match JSONMatch,
	message int,
) (taken int, value string, typed bool) {
	switch v := match.Variant.(type) {
	case StringJSONMatch:
		return claim(c.strings, v.Value, message), strconv.Quote(v.Value), true
	case BooleanJSONMatch:
		return claim(c.booleans, v.Value, message), strconv.FormatBool(v.Value), true
	case IntegerJSONMatch:
		k := signedInteger(int64(v.Value))
		return c.claimInteger(k, message), k.String(), true
	case UnsignedJSONMatch:
		k := integer{bits: uint64(v.Value)}
		return c.claimInteger(k, message), k.String(), true
	case FloatJSONMatch:
		f := float64(v.Value)
		taken = claim(c.floats, f, message)
		if k, ok := c.rounded[f]; ok && taken < 0 {
			return c.integers[k], k.String(), true
		}
		return taken, strconv.FormatFloat(f, 'g', -1, 64), true
	}
	return 0, "", false
}

// clone returns a copy of c that a claim does not share.
func (c *JSONClaims) clone() *JSONClaims {
	return &JSONClaims{
		strings:  maps.Clone(c.strings),
		booleans: maps.Clone(c.booleans),
		integers: maps.Clone(c.integers),
		floats:   maps.Clone(c.floats),
		rounded:  maps.Clone(c.rounded),
	}
}

// claimInteger is claim for an integer rule, which also meets a float rule that it
// rounds to.
func (c *JSONClaims) claimInteger(k integer, message int) int {
	taken := claim(c.integers, k, message)
	if f, ok := c.floats[k.float()]; ok && taken < 0 {
		taken = f
	}
	if _, ok := c.rounded[k.float()]; !ok {
		c.rounded[k.float()] = k
	}
	return taken
}

// claim maps key to message in m. It returns the message that already held key, or -1.
func claim[K comparable](m map[K]int, key K, message int) int {
	if held, ok := m[key]; ok {
		return held
	}
	m[key] = message
	return -1
}

// Text returns the message whose rule meets the string that text holds.
func (c *JSONClaims) Text(text []byte) (message int, ok bool) {
	message, ok = c.strings[string(text)]
	return message, ok
}

// Boolean returns the message whose rule meets v.
func (c *JSONClaims) Boolean(v bool) (message int, ok bool) {
	message, ok = c.booleans[v]
	return message, ok
}

// Number returns the message whose rule meets the JSON number value. With no number
// rule, no number matches, even one that does not parse. It returns the error of
// xjson.ParseNumber when value does not parse.
func (c *JSONClaims) Number(value jsontext.Value) (message int, ok bool, err error) {
	if len(c.integers) == 0 && len(c.floats) == 0 {
		return 0, false, nil
	}
	n, err := xjson.ParseNumber(value)
	if err != nil {
		return 0, false, err
	}
	if k, isInteger := integerOf(n); isInteger {
		message, ok = c.integers[k]
	}
	if !ok {
		message, ok = c.floats[n.Float64()]
	}
	return message, ok, nil
}

// integerOf returns n as the value of an integer rule. ok is false when n is not an
// integer that an int64 or a uint64 holds.
func integerOf(n xjson.ParsedNumber) (integer, bool) {
	if v, ok := n.Int64(); ok {
		return signedInteger(v), true
	}
	v, ok := n.Uint64()
	return integer{bits: v}, ok
}

// CANClaims maps the CAN identifiers of messages, under their masks, to the messages,
// as the Driver matches frames. The zero value holds no identifier.
type CANClaims struct {
	claims []canClaim
}

// canClaim is a CAN identifier under its mask.
type canClaim struct {
	id, mask uint32
	extended bool
	message  int
}

// Claim maps the frames that id meets to message. It returns the earliest message whose
// identifier meets a frame that id also meets, and the identifier of such a frame. ok
// is false when there is no such message. An id that exceeds the maximum of its kind
// claims nothing. A J1939 message meets the frames of its group at any priority, since
// the J1939-21 transport protocol does not carry the priority of a message.
func (c *CANClaims) Claim(
	id CANIdentifier,
	message int,
) (taken int, shared uint32, ok bool) {
	limit := MaxCANID(id)
	if id.ID > limit {
		return 0, 0, false
	}
	mask := limit
	if id.Mask != nil {
		mask = *id.Mask & limit
	}
	if _, ok := id.Transport.Variant.(J1939Transport); ok {
		mask &^= priorityMask
	}
	rule := canClaim{
		id:       id.ID & mask,
		mask:     mask,
		extended: id.Extended,
		message:  message,
	}
	for _, other := range c.claims {
		if other.extended == rule.extended &&
			(other.id^rule.id)&other.mask&rule.mask == 0 {
			taken, shared, ok = other.message, other.id&other.mask|rule.id&rule.mask, true
			break
		}
	}
	c.claims = append(c.claims, rule)
	return taken, shared, ok
}
