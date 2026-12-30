// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package iterator

import (
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/units"
	"github.com/synnaxlabs/x/telem"
)

//go:generate go tool stringer -type=Command

// Command is an operation that can be executed on an Iterator.
type Command uint8

// AutoSpan instructs Next and Prev to automatically size each chunk so the iterator
// returns all data in the current view in a single step.
const AutoSpan = cesium.AutoSpan

const (
	// CommandNext advances the iterator forward by a span and returns the data in
	// range.
	CommandNext Command = iota + 1
	// CommandPrev moves the iterator backward by a span and returns the data in range.
	CommandPrev
	// CommandSeekFirst positions the iterator at the first sample.
	CommandSeekFirst
	// CommandSeekLast positions the iterator at the last sample.
	CommandSeekLast
	// CommandSeekLE positions the iterator at the last sample at or before a timestamp.
	CommandSeekLE
	// CommandSeekGE positions the iterator at the first sample at or after a timestamp.
	CommandSeekGE
	// CommandValid reports whether the iterator is currently positioned on valid data.
	CommandValid
	// CommandError returns any error accumulated by the iterator.
	CommandError
	// CommandSetBounds sets the time bounds the iterator operates over.
	CommandSetBounds
)

// Request is a request to an Iterator.
type Request struct {
	// Keys should only be set when opening the Iterator.
	Keys channel.Keys `json:"keys"`
	// Bounds should be set during calls to SetBounds.
	Bounds telem.TimeRange `json:"bounds"`
	// Stamp should be set during calls to SeekLE and SeekGE.
	Stamp telem.TimeStamp `json:"stamp"`
	// Span should be set during calls to Next and Prev.
	Span telem.TimeSpan `json:"span"`
	// ChunkSize should only be set when opening the Iterator.
	ChunkSize int64 `json:"chunk_size"`
	// Reduction should only be set when opening the Iterator.
	Reduction telem.Reduction `json:"reduction"`
	// UntimedKeys are the keys among Keys that the read needs with no time. Only the
	// API reads it, from the request that opens an iterator of the service layer, so
	// this layer ignores it.
	UntimedKeys channel.Keys `json:"untimed_keys"`
	// Contiguous is true for a reader that uses the alignments of calculated samples
	// only to pair the series of one frame with their times. The alignments then are
	// not those of a live stream or of another read, so the reader never joins by them.
	// As with UntimedKeys, only the API reads it.
	Contiguous bool `json:"contiguous"`
	// Units is the unit that the reader gets each channel in. As with UntimedKeys, only
	// the API reads it.
	Units units.Selection `json:"units"`
	// Command is the command to execute on the Iterator.
	Command Command `json:"command"`
}

//go:generate go tool stringer -type=ResponseVariant

// ResponseVariant is the kind of Response returned by an Iterator.
type ResponseVariant uint8

const (
	// ResponseVariantAck is a response that indicates that an iteration request was
	// acknowledged.
	ResponseVariantAck ResponseVariant = iota + 1
	// ResponseVariantData is a response that indicates that an iteration request
	// returned data.
	ResponseVariantData
)

// Response is a response from an Iterator.
type Response struct {
	// Error is only relevant for variant ResponseVariantAck. It is an error returned
	// during a call to Iterator.Error
	Error error `json:"error"`
	// Frame is only relevant for variant ResponseVariantData. It is the data returned
	// by the Iterator.
	Frame frame.Frame `json:"frame"`
	// SeqNum is the position of the request that triggered the response, counting the
	// requests of the iterator from 0.
	SeqNum int `json:"seq_num"`
	// Variant is the type of response returned.
	Variant ResponseVariant `json:"variant"`
	// Command is the command that produced this response. It is non-zero only for
	// acknowledgment responses.
	Command Command `json:"command"`
	// Ack is only relevant for variant ResponseVariantAck. Is true if the Iterator
	// successfully executed the request.
	Ack bool `json:"ack"`
	// Units is, in the reply of the API to the request that opens an iterator only, the
	// selection that gives another reader the same numbers.
	Units units.Selection `json:"units,omitzero"`
}
