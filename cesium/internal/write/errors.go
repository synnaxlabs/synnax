// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package write

import (
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// ErrTakeoverRefused marks an error of Takeover because the first writer cannot
// give its keys: when it failed, closed, or is bounded, or when the commit or the
// sync of the move breaks it. Takeover moved no key of the clock that failed. Once
// that writer closes, a write of the next writer claims its keys.
var ErrTakeoverRefused = errors.New("refused the takeover of the writer")

// ErrSamplesTakenBack marks each error of the error handler for committed samples
// that a failed Sync took out of view, which readers may have seen. The error names
// the channel and the time range, and wraps the error of the Sync. It also marks
// the error of that Sync where the call that ran it returns the error.
var ErrSamplesTakenBack = errors.New("took back committed samples that a sync lost")

// LateError is the refusal, by a writer with WriterConfig.SkipsLate, of a write with a
// stamp that is not after the one before it, or whose time holds stored samples. The
// write stored nothing, and the writer stays open.
type LateError struct {
	// Clock is the clock of the refused samples, as Writer.Clocks returns it.
	Clock channel.Key
	// Stamp is the first stamp that does not fit, and Last the one that it had to come
	// after.
	Stamp, Last telem.TimeStamp
	cause       error
}

// newLate returns the LateError of clock with the text of cause.
func newLate(clock channel.Key, stamp, last telem.TimeStamp, cause error) error {
	return LateError{
		Clock: clock,
		Stamp: stamp,
		Last:  last,
		cause: cause,
	}
}

func (e LateError) Error() string { return e.cause.Error() }

func (e LateError) Unwrap() error { return e.cause }
