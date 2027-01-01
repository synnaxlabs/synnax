// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v0 holds the frozen version 0 color format, with an alpha from 0 to 1.
// Version 1 reuses its types, and the version 2 migration reads them to upgrade stored
// colors.
package v0

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"strconv"
	"strings"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
	"github.com/vmihailenco/msgpack/v5"
	"github.com/vmihailenco/msgpack/v5/msgpcode"
)

// FromHex parses a hex color string into a Color. Supports 6 or 8 character hex strings
// with or without a leading '#'.
func FromHex(s string) (Color, error) {
	s = strings.TrimPrefix(s, "#")
	var r, g, b, a uint8
	switch len(s) {
	case 6:
		_, err := fmt.Sscanf(s, "%02x%02x%02x", &r, &g, &b)
		if err != nil {
			return Color{}, errors.Wrapf(
				validate.ErrValidation, "invalid hex color: %q", s,
			)
		}
		return Color{R: r, G: g, B: b, A: 1}, nil
	case 8:
		_, err := fmt.Sscanf(s, "%02x%02x%02x%02x", &r, &g, &b, &a)
		if err != nil {
			return Color{}, errors.Wrapf(
				validate.ErrValidation, "invalid hex color: %q", s,
			)
		}
		return Color{R: r, G: g, B: b, A: float64(a) / 255}, nil
	default:
		return Color{}, errors.Wrapf(
			validate.ErrValidation, "invalid hex color length: %q", s,
		)
	}
}

// normalizeAlpha lifts a legacy 0-255 alpha onto the current 0-1 scale. Old Consoles
// persisted alpha as a fourth 0-255 channel; the current format caps alpha at 1, so
// any larger value is legacy. Values in (1, 2] clamp to 1 instead of dividing: a
// legacy alpha that small means a sub-1% opacity no user sets, while a current-scale
// value nudged past 1 by float error means opaque. An alpha above 255 fits neither
// scale and fails validation.
func normalizeAlpha(a float64) (float64, error) {
	if a <= 1 {
		return a, nil
	}
	if a <= 2 {
		return 1, nil
	}
	if a > 255 {
		return 0, errors.Wrapf(
			validate.ErrValidation, "alpha %v is above the 0-255 scale", a,
		)
	}
	return a / 255, nil
}

// parseChannel parses a single RGB channel. A value outside 0-255 fails validation
// rather than wrapping through the uint8 conversion.
func parseChannel(n jsontext.Value) (uint8, error) {
	if n.Kind() != '0' {
		return 0, errors.Wrapf(
			validate.ErrValidation, "color channel %s is not a number", n,
		)
	}
	v, err := strconv.ParseInt(string(n), 10, 64)
	if err != nil {
		return 0, err
	}
	if v < 0 || v > 255 {
		return 0, errors.Wrapf(
			validate.ErrValidation, "color channel %v is outside the 0-255 range", v,
		)
	}
	return uint8(v), nil
}

// fromNumbers parses an [R, G, B] or [R, G, B, A] number tuple into a Color.
func fromNumbers(arr []jsontext.Value) (Color, error) {
	r, err := parseChannel(arr[0])
	if err != nil {
		return Color{}, err
	}
	g, err := parseChannel(arr[1])
	if err != nil {
		return Color{}, err
	}
	b, err := parseChannel(arr[2])
	if err != nil {
		return Color{}, err
	}
	a := 1.0
	if len(arr) == 4 {
		if a, err = strconv.ParseFloat(string(arr[3]), 64); err != nil {
			return Color{}, err
		}
		if a, err = normalizeAlpha(a); err != nil {
			return Color{}, err
		}
	}
	return Color{R: r, G: g, B: b, A: a}, nil
}

// UnmarshalJSONFrom supports four formats:
//   - string: "#ff0000" or "#ff000080"
//   - array:  [255, 0, 0, 1.0]
//   - object: {"r": 255, "g": 0, "b": 0, "a": 1.0}
//   - legacy object: {"rgba255": [255, 0, 0, 1.0]}
//
// JSON null and the empty string both decode to the zero Color. An alpha above 1 is
// lifted from the legacy 0-255 scale onto 0-1.
func (c *Color) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	data, err := dec.ReadValue()
	if err != nil {
		return err
	}
	switch data.Kind() {
	case 'n':
		*c = Color{}
		return nil
	case '"':
		var s string
		if err = json.Unmarshal(data, &s); err != nil {
			return err
		}
		if s == "" {
			*c = Color{}
			return nil
		}
		*c, err = FromHex(s)
		return err
	case '[':
		var arr []jsontext.Value
		if err = json.Unmarshal(data, &arr); err != nil {
			return err
		}
		if len(arr) != 3 && len(arr) != 4 {
			return errors.Newf("invalid color array length: %d", len(arr))
		}
		*c, err = fromNumbers(arr)
		return err
	case '{':
		return c.unmarshalObject(data)
	default:
		return errors.Newf("cannot unmarshal color from: %s", data)
	}
}

// unmarshalObject decodes the current {"r","g","b","a"} form, falling back to the
// legacy {"rgba255": [...]} form.
func (c *Color) unmarshalObject(data jsontext.Value) error {
	var legacy struct {
		RGBA255 []jsontext.Value `json:"rgba255"`
	}
	if err := json.Unmarshal(data, &legacy); err == nil &&
		(len(legacy.RGBA255) == 3 || len(legacy.RGBA255) == 4) {
		parsed, err := fromNumbers(legacy.RGBA255)
		if err != nil {
			return err
		}
		*c = parsed
		return nil
	}
	type colorAlias Color
	var obj colorAlias
	if err := json.Unmarshal(data, &obj); err != nil {
		return errors.Newf("cannot unmarshal color from: %s", data)
	}
	a, err := normalizeAlpha(obj.A)
	if err != nil {
		return err
	}
	obj.A = a
	*c = Color(obj)
	return nil
}

// DecodeMsgpack supports backwards-compatible decoding from MessagePack. Old data
// stored as a hex string decodes to its color, and any other string decodes to the zero
// color. Also handles map (struct) and array formats.
func (c *Color) DecodeMsgpack(dec *msgpack.Decoder) error {
	code, err := dec.PeekCode()
	if err != nil {
		return err
	}

	if code == msgpcode.Nil {
		if err := dec.DecodeNil(); err != nil {
			return err
		}
		*c = Color{}
		return nil
	}

	if msgpcode.IsString(code) {
		s, err := dec.DecodeString()
		if err != nil {
			return err
		}
		// Before v0.52 a color was a free string, and Consoles drew only 6 or 8 digit
		// hex. Any other string meant no color.
		parsed, err := FromHex(s)
		if err != nil {
			parsed = Color{}
		}
		*c = parsed
		return nil
	}

	if msgpcode.IsFixedArray(code) || code == msgpcode.Array16 ||
		code == msgpcode.Array32 {
		parsed, err := decodeMsgpackArray(dec)
		if err != nil {
			return err
		}
		*c = parsed
		return nil
	}

	// Default: map (struct) format
	type colorAlias Color
	var obj colorAlias
	if err := dec.Decode(&obj); err != nil {
		return err
	}
	a, err := normalizeAlpha(obj.A)
	if err != nil {
		return err
	}
	obj.A = a
	*c = Color(obj)
	return nil
}

// decodeMsgpackArray decodes a color stored as an [r, g, b] or [r, g, b, a] array.
func decodeMsgpackArray(dec *msgpack.Decoder) (Color, error) {
	arrLen, err := dec.DecodeArrayLen()
	if err != nil {
		return Color{}, err
	}
	if arrLen < 3 || arrLen > 4 {
		return Color{}, errors.Newf("invalid color array length: %d", arrLen)
	}
	r, err := dec.DecodeUint8()
	if err != nil {
		return Color{}, err
	}
	g, err := dec.DecodeUint8()
	if err != nil {
		return Color{}, err
	}
	b, err := dec.DecodeUint8()
	if err != nil {
		return Color{}, err
	}
	a := 1.0
	if arrLen == 4 {
		a, err = dec.DecodeFloat64()
		if err != nil {
			return Color{}, err
		}
		if a, err = normalizeAlpha(a); err != nil {
			return Color{}, err
		}
	}
	return Color{R: r, G: g, B: b, A: a}, nil
}
