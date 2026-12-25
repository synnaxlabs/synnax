// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium

import (
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

const overlapType = "sy.validation.overlap"

// overlapError is a decoded write conflict. It keeps the message of the encoded
// error.
type overlapError struct{ msg string }

func (e overlapError) Error() string { return e.msg }

func (overlapError) Is(target error) bool {
	return target == state.ErrWriteConflict || target == validate.ErrValidation
}

// LateError is the refusal, by a writer with WriterConfig.SkipsLate, of a write with a
// stamp that is not after the one before it, or whose time holds stored samples. The
// write stored nothing, and the writer stays open.
type LateError struct {
	// Clock is the clock of the refused samples, as Writer.Clocks returns it.
	Clock ChannelKey
	// Stamp is the first stamp that does not fit, and Last the one that it had to come
	// after.
	Stamp, Last telem.TimeStamp
	cause       error
}

// newLate returns the LateError of clock with the text of cause.
func newLate(clock ChannelKey, stamp, last telem.TimeStamp, cause error) error {
	return LateError{
		Clock: clock,
		Stamp: stamp,
		Last:  last,
		cause: cause,
	}
}

func (e LateError) Error() string { return e.cause.Error() }

func (e LateError) Unwrap() error { return e.cause }

func encode(_ *errors.Codec, err error) (errors.Payload, bool) {
	if !errors.CheapIs(err, state.ErrWriteConflict) {
		return errors.Payload{}, false
	}
	return errors.Payload{
		Type: overlapType,
		Data: errors.MessageWithout(err, validate.ErrValidation),
	}, true
}

func decode(_ *errors.Codec, p errors.Payload) (error, bool) {
	if p.Type != overlapType {
		return nil, false
	}
	return overlapError{msg: p.Data}, true
}

// ErrorProvider encodes and decodes the error of a write that overlaps stored data as
// type sy.validation.overlap, so a client can tell it from other validation errors. It
// must come before the validation provider, which would encode it as a plain validation
// error.
func ErrorProvider() errors.Provider {
	return errors.Provider{Encode: encode, Decode: decode}
}
