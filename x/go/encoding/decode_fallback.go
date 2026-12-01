// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package encoding

import (
	"bytes"
	"io"

	"github.com/synnaxlabs/x/errors"
)

type decodeFallbackCodec struct {
	base     Codec
	decoders []Decoder
}

// NewDecodeFallbackCodec returns a Codec that encodes with base. It decodes with base,
// then with each fallback in order, until one succeeds.
func NewDecodeFallbackCodec(base Codec, fallbacks ...Decoder) Codec {
	return &decodeFallbackCodec{
		base:     base,
		decoders: append([]Decoder{base}, fallbacks...),
	}
}

func (f *decodeFallbackCodec) Encode(value any) ([]byte, error) {
	return f.base.Encode(value)
}

func (f *decodeFallbackCodec) EncodeStream(w io.Writer, value any) error {
	return f.base.EncodeStream(w, value)
}

func (f *decodeFallbackCodec) Decode(data []byte, value any) error {
	var errs []error
	for _, c := range f.decoders {
		if err := c.Decode(data, value); err != nil {
			errs = append(errs, err)
		} else {
			return nil
		}
	}
	return errors.Wrap(errors.Join(errs...), "all codecs failed to decode")
}

func (f *decodeFallbackCodec) DecodeStream(r io.Reader, value any) error {
	// We need to read out all the data here, otherwise an initial codec that fails will
	// leave the reader in a bad state. It's not ideal, but we need to do it.
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	var errs []error
	for _, c := range f.decoders {
		if err = c.DecodeStream(bytes.NewReader(data), value); err != nil {
			errs = append(errs, err)
		} else {
			return nil
		}
	}
	return errors.Wrap(errors.Join(errs...), "all codecs failed to decode")
}
