// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil writes MessagePack the way earlier releases stored it, so specs
// can build legacy data. Only tests import it.
package testutil

import (
	"bytes"
	"io"

	"github.com/synnaxlabs/x/encoding"
	xmsgpack "github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/vmihailenco/msgpack/v5"
)

// Marshal encodes v as MessagePack. A struct field without a msgpack tag takes its name
// from its json tag.
func Marshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	if err := encode(&buf, v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func encode(w io.Writer, v any) error {
	enc := msgpack.GetEncoder()
	defer msgpack.PutEncoder(enc)
	enc.Reset(w)
	enc.SetCustomStructTag("json")
	return enc.Encode(v)
}

// Codec encodes with Marshal and decodes with the production MessagePack decoder.
var Codec encoding.Codec = codec{}

type codec struct{}

func (codec) Encode(v any) ([]byte, error) {
	b, err := Marshal(v)
	if err != nil {
		return nil, encoding.SugarEncodingError(v, err)
	}
	return b, nil
}

func (codec) EncodeStream(w io.Writer, v any) error {
	if err := encode(w, v); err != nil {
		return encoding.SugarEncodingError(v, err)
	}
	return nil
}

func (codec) Decode(
	data []byte,
	v any,
) error {
	return xmsgpack.Decoder.Decode(data, v)
}

func (codec) DecodeStream(r io.Reader, v any) error {
	return xmsgpack.Decoder.DecodeStream(r, v)
}
