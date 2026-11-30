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
	"encoding/json/jsontext"
	"encoding/json/v2"

	"github.com/synnaxlabs/x/errors"
	"github.com/vmihailenco/msgpack/v5"
)

// Object is a JSON object. It decodes legacy MessagePack data, which holds it either as
// a map or as a string of JSON text. In the text, invalid UTF-8 and lone surrogates
// become U+FFFD, and the last of duplicate keys wins.
type Object map[string]any

func (o *Object) DecodeMsgpack(dec *msgpack.Decoder) error {
	v, err := dec.DecodeInterface()
	if err != nil {
		return err
	}
	if v == nil {
		*o = nil
		return nil
	}
	switch val := v.(type) {
	case string:
		m := make(map[string]any)
		if len(val) != 0 {
			if err = json.Unmarshal(
				[]byte(val),
				&m,
				jsontext.AllowInvalidUTF8(true),
				jsontext.AllowDuplicateNames(true),
			); err != nil {
				return errors.Wrapf(
					err,
					"failed to unmarshal JSON string into Object",
				)
			}
		}
		*o = m
	case map[string]any:
		*o = val
	case map[any]any:
		m := make(map[string]any, len(val))
		for k, v := range val {
			ks, ok := k.(string)
			if !ok {
				return errors.Newf("Object: non-string key %T in map", k)
			}
			m[ks] = v
		}
		*o = m
	default:
		return errors.Newf("Object: unsupported type %T", v)
	}
	return nil
}

// NewObject encodes v, which must marshal to a JSON object, as an Object. It is the
// inverse of Object.Unmarshal.
func NewObject(v any) (Object, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var o Object
	if err = json.Unmarshal(b, &o); err != nil {
		return nil, errors.Wrapf(err, "%T does not marshal to a JSON object", v)
	}
	return o, nil
}

// Unmarshal decodes the object into into, as JSON.
func (o Object) Unmarshal(into any) error {
	b, err := json.Marshal(o)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, into)
}
