// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package query defines the errors that queries return, such as not found and unique
// violation. It encodes them so that they can go over a network.
package query

import (
	"fmt"
	"strings"

	"github.com/synnaxlabs/x/errors"
)

var (
	ErrQuery = errors.New("query")
	// ErrNotFound is returned when a requested entity cannot be found.
	ErrNotFound = errors.Wrap(ErrQuery, "not found")
	// ErrMultipleFound is returned when a query for one entity finds more than one.
	ErrMultipleFound = errors.Wrap(ErrQuery, "multiple found")
	// ErrUniqueViolation is returned when a unique constraint on a particular entity is
	// violated.
	ErrUniqueViolation = errors.Wrap(ErrQuery, "unique violation")
	// ErrInvalidParameters is returned when a query has invalid parameters.
	ErrInvalidParameters = errors.Wrap(ErrQuery, "invalid parameters")
	// ErrUnsupported is returned when a query targets an entity that cannot answer it.
	ErrUnsupported = errors.Wrap(ErrQuery, "unsupported")
)

// NotFound returns an error that matches ErrNotFound and whose text is format and args
// alone, with no ": not found" after them, also once it is encoded and decoded.
func NotFound(format string, args ...any) error {
	return textError{sentinel: ErrNotFound, msg: fmt.Sprintf(format, args...)}
}

// MultipleFound returns an error that matches ErrMultipleFound and whose text is format
// and args alone, as NotFound does.
func MultipleFound(format string, args ...any) error {
	return textError{sentinel: ErrMultipleFound, msg: fmt.Sprintf(format, args...)}
}

// textError matches sentinel and has only the text msg.
type textError struct {
	sentinel error
	msg      string
}

func (e textError) Error() string { return e.msg }

func (e textError) Is(target error) bool {
	return target == e.sentinel || target == ErrQuery
}

const (
	typePrefix        = "sy.query"
	uniqueViolation   = typePrefix + ".unique_violation"
	notFound          = typePrefix + ".not_found"
	multipleFound     = typePrefix + ".multiple_results"
	invalidParameters = typePrefix + ".invalid_parameters"
	unsupported       = typePrefix + ".unsupported"
)

// wrap decodes data into ref. The sentinel text that data ends with is not repeated.
func wrap(ref error, data string) error {
	if data == ref.Error() {
		return ref
	}
	if detail, ok := strings.CutSuffix(data, ": "+ref.Error()); ok {
		return errors.Wrap(ref, detail)
	}
	return errors.Wrap(ref, data)
}

// decodeText decodes data as wrap does when the sentinel text ends it. Otherwise, it
// returns an error with the text data alone, as NotFound and MultipleFound do.
func decodeText(ref error, data string) error {
	if data == ref.Error() || strings.HasSuffix(data, ": "+ref.Error()) {
		return wrap(ref, data)
	}
	return textError{sentinel: ref, msg: data}
}

func encode(_ *errors.Codec, err error) (errors.Payload, bool) {
	if errors.CheapIs(err, ErrNotFound) {
		return errors.Payload{
			Type: notFound,
			Data: err.Error(),
		}, true
	}
	if errors.CheapIs(err, ErrMultipleFound) {
		return errors.Payload{
			Type: multipleFound,
			Data: err.Error(),
		}, true
	}
	if errors.CheapIs(err, ErrUniqueViolation) {
		return errors.Payload{
			Type: uniqueViolation,
			Data: err.Error(),
		}, true
	}
	if errors.CheapIs(err, ErrInvalidParameters) {
		return errors.Payload{
			Type: invalidParameters,
			Data: err.Error(),
		}, true
	}
	if errors.CheapIs(err, ErrUnsupported) {
		return errors.Payload{
			Type: unsupported,
			Data: err.Error(),
		}, true
	}
	if errors.CheapIs(err, ErrQuery) {
		return errors.Payload{
			Type: typePrefix,
			Data: err.Error(),
		}, true
	}
	return errors.Payload{}, false
}

func decode(_ *errors.Codec, pld errors.Payload) (error, bool) {
	switch pld.Type {
	case notFound:
		return decodeText(ErrNotFound, pld.Data), true
	case multipleFound:
		return decodeText(ErrMultipleFound, pld.Data), true
	case uniqueViolation:
		return wrap(ErrUniqueViolation, pld.Data), true
	case invalidParameters:
		return wrap(ErrInvalidParameters, pld.Data), true
	case unsupported:
		return wrap(ErrUnsupported, pld.Data), true
	}
	if strings.HasPrefix(pld.Type, typePrefix) {
		return wrap(ErrQuery, pld.Data), true
	}
	return nil, false
}

// ErrorProvider encodes and decodes query errors for an errors.Codec.
func ErrorProvider() errors.Provider {
	return errors.Provider{Encode: encode, Decode: decode}
}
