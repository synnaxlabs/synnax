// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v0 holds the version 0 format of an RTSP camera, which is the current one.
package v0

import (
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
	"github.com/vmihailenco/msgpack/v5"
)

var (
	_ msgpack.CustomEncoder = Auth{}
	_ msgpack.CustomDecoder = (*Auth)(nil)
)

// EncodeMsgpack implements msgpack.CustomEncoder. It writes the active variant's fields
// with its type under "type", the same shape as the JSON encoding.
func (u Auth) EncodeMsgpack(enc *msgpack.Encoder) error {
	switch v := u.Variant.(type) {
	case nil:
		return enc.EncodeNil()
	case NoneAuth:
		return enc.Encode(struct {
			Type AuthType `msgpack:"type"`
		}{Type: NoneAuthType})
	case UsernameAuth:
		return enc.Encode(struct {
			Type AuthType `msgpack:"type"`
			UsernameAuth
		}{Type: UsernameAuthType, UsernameAuth: v})
	default:
		return errors.Newf("Auth: unknown variant %T", v)
	}
}

// DecodeMsgpack implements msgpack.CustomDecoder. An omitted field takes its default,
// as in the JSON encoding. It returns a validation error for an unknown type.
func (u *Auth) DecodeMsgpack(dec *msgpack.Decoder) error {
	raw, err := dec.DecodeRaw()
	if err != nil {
		return err
	}
	var disc struct {
		Type AuthType `msgpack:"type"`
	}
	if err := msgpack.Unmarshal(raw, &disc); err != nil {
		return err
	}
	switch disc.Type {
	case NoneAuthType:
		u.Variant = NoneAuth{}
	case UsernameAuthType:
		var v UsernameAuth
		if err := msgpack.Unmarshal(raw, &v); err != nil {
			return err
		}
		u.Variant = v
	default:
		return errors.Wrapf(validate.ErrValidation, "unknown auth type %q", disc.Type)
	}
	return nil
}
