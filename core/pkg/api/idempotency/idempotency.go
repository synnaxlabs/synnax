// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package idempotency reads the idempotency key of a request and defines the errors of
// a keyed create.
package idempotency

import (
	"strings"

	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// Header is the name of the param that carries the idempotency key of a request. gRPC
// carries it in lowercase.
const Header = "Idempotency-Key"

// maxKeyLength is the longest key the Core accepts, in bytes.
const maxKeyLength = 255

var (
	// ErrInProgress is returned when a create with the same key is still running. The
	// caller retries.
	ErrInProgress = errors.New("a request with this idempotency key is in progress")
	// ErrMismatch is returned when a create reuses the key of another request.
	ErrMismatch = errors.New("the idempotency key was used for another request")
)

const (
	errorType      = "sy.idempotency"
	inProgressType = errorType + ".in_progress"
	mismatchType   = errorType + ".mismatch"
)

// ErrorProvider encodes and decodes idempotency errors for an errors.Codec.
func ErrorProvider() errors.Provider {
	return errors.Provider{
		Encode: func(_ *errors.Codec, err error) (errors.Payload, bool) {
			if errors.CheapIs(err, ErrInProgress) {
				return errors.Payload{Type: inProgressType, Data: err.Error()}, true
			}
			if errors.CheapIs(err, ErrMismatch) {
				return errors.Payload{Type: mismatchType, Data: err.Error()}, true
			}
			return errors.Payload{}, false
		},
		Decode: func(_ *errors.Codec, p errors.Payload) (error, bool) {
			switch p.Type {
			case inProgressType:
				return ErrInProgress, true
			case mismatchType:
				return ErrMismatch, true
			}
			return nil, false
		},
	}
}

// Has reports whether params carry an idempotency key, valid or not.
func Has(params freighter.Params) bool {
	_, ok := get(params)
	return ok
}

// Key returns the idempotency key that params carry, and false when they carry none.
// The key is an RFC 9651 sf-string, so it travels quoted. It returns a validation error
// for a value that is not one, or for an empty or overlong key.
func Key(params freighter.Params) (string, bool, error) {
	raw, ok := get(params)
	if !ok {
		return "", false, nil
	}
	k, err := parseString(raw)
	if err != nil {
		return "", true, err
	}
	if k == "" {
		return "", true, errors.Wrapf(
			validate.ErrValidation,
			"%s must not be empty",
			Header,
		)
	}
	if len(k) > maxKeyLength {
		return "", true, errors.Wrapf(
			validate.ErrValidation,
			"%s must be at most %d bytes",
			Header,
			maxKeyLength,
		)
	}
	return k, true, nil
}

func get(params freighter.Params) (string, bool) {
	v, ok := params.Get(Header)
	if !ok {
		if v, ok = params.Get(strings.ToLower(Header)); !ok {
			return "", false
		}
	}
	s, ok := v.(string)
	return s, ok
}

// parseString parses s as an RFC 9651 sf-string: printable ASCII in double quotes,
// where a backslash escapes a quote or a backslash.
func parseString(s string) (string, error) {
	errInvalid := errors.Wrapf(
		validate.ErrValidation,
		`%s must be a quoted string, such as "8e03978e"`,
		Header,
	)
	s = strings.TrimSpace(s)
	if len(s) < 2 || s[0] != '"' || s[len(s)-1] != '"' {
		return "", errInvalid
	}
	var b strings.Builder
	for i := 1; i < len(s)-1; i++ {
		c := s[i]
		switch {
		case c == '\\':
			i++
			if i == len(s)-1 || (s[i] != '"' && s[i] != '\\') {
				return "", errInvalid
			}
			b.WriteByte(s[i])
		case c == '"' || c < 0x20 || c > 0x7e:
			return "", errInvalid
		default:
			b.WriteByte(c)
		}
	}
	return b.String(), nil
}
