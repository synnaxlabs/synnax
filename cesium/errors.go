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
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/x/errors"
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
	return target == domain.ErrWriteConflict || target == validate.ErrValidation
}

// unstampedError is an ErrSamplesDropped. A new one holds its index channel as a
// ChannelError in index, after msg, so the Core names the index as it names the
// channel. A decoded one holds the whole message in msg.
type unstampedError struct {
	msg   string
	index error
}

func (e unstampedError) Error() string {
	if e.index == nil {
		return e.msg
	}
	return e.msg + e.index.Error()
}

func (e unstampedError) Unwrap() error { return e.index }

// newUnstamped returns an ErrSamplesDropped of key for n samples, which msg names, with
// no timestamps in the index channel of key. todo says what the caller must do first.
func newUnstamped(key, index ChannelKey, msg string, n uint32, todo string) error {
	return channel.Wrap(key, unstampedError{
		msg:   "count " + strconv.FormatUint(uint64(n), 10) + ": " + msg + " in index ",
		index: channel.Wrap(index, errors.New(todo)),
	})
}

func (unstampedError) Is(target error) bool {
	return target == ErrSamplesDropped || target == index.ErrDiscontinuous ||
		target == validate.ErrValidation
}

func encode(_ *errors.Codec, err error) (errors.Payload, bool) {
	var t string
	switch {
	case errors.CheapIs(err, domain.ErrWriteConflict):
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
