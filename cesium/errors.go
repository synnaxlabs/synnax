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
	"strconv"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

const (
	overlapType   = "sy.validation.overlap"
	unstampedType = "sy.validation.unstamped"
)

// overlapError is a decoded write conflict. It keeps the message of the encoded
// error.
type overlapError struct{ msg string }

func (e overlapError) Error() string { return e.msg }

func (overlapError) Is(target error) bool {
	return target == state.ErrWriteConflict || target == validate.ErrValidation
}

// unstampedError is an ErrSamplesDropped. A new one holds the channel that times the
// samples as a ChannelError in from, after msg, so the Core names it as it names the
// channel of the samples. A decoded one holds the whole message in msg.
type unstampedError struct {
	msg  string
	from error
}

func (e unstampedError) Error() string {
	if e.from == nil {
		return e.msg
	}
	return e.msg + e.from.Error()
}

func (e unstampedError) Unwrap() error { return e.from }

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

// newUnstamped returns an ErrSamplesDropped of key for n samples, which msg names, with
// no timestamps from the channel from. todo says what the caller must do first with the
// samples of from.
func newUnstamped(key, from ChannelKey, msg string, n uint32, todo string) error {
	return channel.Wrap(key, unstampedError{
		msg:  "count " + strconv.FormatUint(uint64(n), 10) + ": " + msg + " from ",
		from: channel.Wrap(from, errors.New(todo)),
	})
}

func (unstampedError) Is(target error) bool {
	return target == ErrSamplesDropped || target == index.ErrDiscontinuous ||
		target == validate.ErrValidation
}

func encode(_ *errors.Codec, err error) (errors.Payload, bool) {
	var t string
	switch {
	case errors.CheapIs(err, state.ErrWriteConflict):
		t = overlapType
	case errors.Is(err, ErrSamplesDropped):
		t = unstampedType
	default:
		return errors.Payload{}, false
	}
	return errors.Payload{
		Type: t,
		Data: errors.MessageWithout(err, validate.ErrValidation),
	}, true
}

func decode(_ *errors.Codec, p errors.Payload) (error, bool) {
	switch p.Type {
	case overlapType:
		return overlapError{msg: p.Data}, true
	case unstampedType:
		return unstampedError{msg: p.Data}, true
	}
	return nil, false
}

// ErrorProvider encodes and decodes the error of a write that overlaps stored data as
// type sy.validation.overlap, so a client can tell it from other validation errors. It
// must come before the validation provider, which would encode it as a plain validation
// error.
func ErrorProvider() errors.Provider {
	return errors.Provider{Encode: encode, Decode: decode}
}
