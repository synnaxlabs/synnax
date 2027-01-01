// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package encoding defines the codec interfaces that encode values to bytes and decode
// them back. It also chains codecs so that decoding falls back to the next codec when
// one fails.
package encoding

import (
	"bytes"
	"io"
	"reflect"

	"github.com/synnaxlabs/x/errors"
)

// Decoder decodes values from binary.
type Decoder interface {
	// Decode decodes data into a pointer value.
	Decode(data []byte, value any) error
	// DecodeStream decodes data from the given reader into a pointer value.
	DecodeStream(r io.Reader, value any) error
}

// Encoder encodes values into binary.
type Encoder interface {
	// Encode encodes the value into binary. It returns the encoded value along with any
	// errors encountered.
	Encode(value any) ([]byte, error)
	// EncodeStream encodes the value into binary and writes it to the given writer. It
	// returns any errors encountered.
	EncodeStream(w io.Writer, value any) error
}

// FileEncoder is an Encoder that names the files its output belongs in, so a caller
// writing a directory can name each file without knowing which codec it holds.
type FileEncoder interface {
	Encoder
	// Extension returns the file extension the encoder's output is written under,
	// leading dot included.
	Extension() string
}

// Codec is an interface that encodes and decodes values.
type Codec interface {
	Decoder
	Encoder
}

// TrimBOM returns text without the UTF-8 byte order marks at its start. Windows
// programs add one to text that they save or pipe, and Windows PowerShell can add two.
func TrimBOM(text []byte) []byte { return bytes.TrimLeft(text, "\ufeff") }

// RemoveBOMs returns text without any UTF-8 byte order mark. Joined files can leave a
// mark in the middle of text, where a PEM decoder does not find the block that follows
// it.
func RemoveBOMs(text []byte) []byte {
	return bytes.ReplaceAll(text, []byte("\ufeff"), nil)
}

// SugarDecodingError names the type that value points to in a decoding error. The
// result wraps base, so errors.Is matches base and the errors it wraps.
func SugarDecodingError(value any, base error) error {
	if base == nil {
		return nil
	}
	return errors.Wrapf(base, "failed to decode %v", typeOf(value))
}

// SugarEncodingError names the type of value, or the type that value points to, in an
// encoding error. The message leaves out the value itself, which can hold a secret. The
// result wraps base, so errors.Is matches base and the errors it wraps.
func SugarEncodingError(value any, base error) error {
	if base == nil {
		return nil
	}
	return errors.Wrapf(base, "failed to encode %v", typeOf(value))
}

func typeOf(value any) reflect.Type {
	t := reflect.TypeOf(value)
	if t != nil && t.Kind() == reflect.Pointer {
		return t.Elem()
	}
	return t
}
