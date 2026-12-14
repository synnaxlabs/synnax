// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package control

import (
	"math"
	"strings"

	"github.com/synnaxlabs/x/errors"
)

const (
	errorPrefix  = "sy.control"
	unauthorized = errorPrefix + ".unauthorized"
	subjectTaken = errorPrefix + ".subject_taken"
	held         = unauthorized + ".held"
	// AuthorityAbsolute control authority is the higher control authority possible.
	AuthorityAbsolute Authority = math.MaxUint8
)

var (
	// ErrControl is a general classification of control error.
	ErrControl = errors.New("control")
	// ErrUnauthorized is returned when a subject does not have authority to perform
	// actions on a resource.
	ErrUnauthorized = errors.Wrap(ErrControl, "unauthorized")
	// ErrSubjectTaken is returned when a writer opens with a control subject that
	// another writer in the same region already holds.
	ErrSubjectTaken = errors.Wrap(ErrControl, "subject taken")
	// ErrHeld is returned when a writer's open or commit reaches a time range that
	// another writer holds. It is an ErrUnauthorized.
	ErrHeld = errors.Wrap(ErrUnauthorized, "held")
)

// HeldError refuses an open or a commit that reaches a time range that another writer
// holds. It matches ErrHeld, and unwraps to the refusal that caused it.
type HeldError struct {
	// Message describes the refusal.
	Message string
	// Cause is the refusal of the storage layer.
	Cause error
}

// Error implements error.
func (e HeldError) Error() string { return e.Message }

// Is reports whether target is ErrHeld or an error that ErrHeld matches.
func (HeldError) Is(target error) bool {
	return target == ErrHeld || target == ErrUnauthorized || target == ErrControl
}

// Unwrap returns the cause of the refusal.
func (e HeldError) Unwrap() error { return e.Cause }

func encode(_ *errors.Codec, err error) (errors.Payload, bool) {
	if errors.CheapIs(err, ErrHeld) {
		return errors.Payload{Type: held, Data: err.Error()}, true
	}
	if errors.CheapIs(err, ErrUnauthorized) {
		return errors.Payload{Type: unauthorized, Data: err.Error()}, true
	}
	if errors.CheapIs(err, ErrSubjectTaken) {
		return errors.Payload{Type: subjectTaken, Data: err.Error()}, true
	}
	return errors.Payload{}, false
}

func decode(_ *errors.Codec, p errors.Payload) (error, bool) {
	if !strings.HasPrefix(p.Type, errorPrefix) {
		return nil, false
	}
	switch p.Type {
	case held:
		return decodeAs(ErrHeld, p.Data), true
	case unauthorized:
		return decodeAs(ErrUnauthorized, p.Data), true
	case subjectTaken:
		return decodeAs(ErrSubjectTaken, p.Data), true
	}
	return errors.Wrap(ErrControl, p.Data), true
}

// decodeAs rebuilds an error that encode wrote from sentinel, so that it matches
// sentinel again.
func decodeAs(sentinel error, data string) error {
	if data == sentinel.Error() {
		return sentinel
	}
	if detail, ok := strings.CutSuffix(data, ": "+sentinel.Error()); ok {
		return errors.Wrap(sentinel, detail)
	}
	return errors.Wrap(sentinel, data)
}

// ErrorProvider encodes and decodes control errors for an errors.Codec.
func ErrorProvider() errors.Provider {
	return errors.Provider{Encode: encode, Decode: decode}
}
