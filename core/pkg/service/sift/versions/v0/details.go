// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v0 holds the frozen version 0 formats of a Sift upload and a Sift stream:
// their stored tasks, and the progress in the details of their statuses. Migrations
// read them to upgrade records that v0.62 wrote.
package v0

import (
	channel "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v0"
	ranger "github.com/synnaxlabs/synnax/pkg/service/ranger/versions/v0"
	"github.com/synnaxlabs/x/telem"
)

// Position is how far a transfer to Sift has reached on one index.
type Position struct {
	// Index is the index channel the position belongs to.
	Index channel.Key `json:"index" msgpack:"index"`
	// Time is the time before which Sift confirmed every sample of the channels on the
	// index.
	Time telem.TimeStamp `json:"time" msgpack:"time"`
}

// ChannelPosition is how far Sift has confirmed the values of one data channel.
type ChannelPosition struct {
	// Channel is the data channel the position belongs to.
	Channel channel.Key `json:"channel" msgpack:"channel"`
	// Time is the time before which Sift confirmed every value of the channel.
	Time telem.TimeStamp `json:"time" msgpack:"time"`
}

// UploadDetails is the state of an upload to Sift, held in the details of its status.
type UploadDetails struct {
	// Device is the key of the Sift device the upload sends to.
	Device string `json:"device" msgpack:"device"`
	// Range is the key of the range whose data the upload sends. An upload of a plain
	// time span has none.
	Range *ranger.Key `json:"range,omitzero" msgpack:"range,omitempty"`
	// TimeRange is the span of data the upload sends.
	TimeRange telem.TimeRange `json:"time_range" msgpack:"time_range"`
	// Channels are the channels the upload sends.
	Channels []channel.Key `json:"channels" msgpack:"channels"`
	// Asset is the name of the Sift asset that receives the data.
	Asset string `json:"asset" msgpack:"asset"`
	// Positions holds, for each index, how far Sift has confirmed the upload.
	Positions []Position `json:"positions" msgpack:"positions"`
	// Samples is the number of values Sift has confirmed.
	Samples int64 `json:"samples" msgpack:"samples"`
}

// StreamDetails is the progress of a stream to Sift, held in the details of its status.
type StreamDetails struct {
	// Start is the time the task started to send from, so a range that ends at or
	// before it gets no run.
	Start telem.TimeStamp `json:"start" msgpack:"start"`
	// Positions holds, for each index, how far Sift has confirmed the stream.
	Positions []Position `json:"positions" msgpack:"positions"`
	// RunsThrough is the time before which every labeled range that ended has a run.
	RunsThrough telem.TimeStamp `json:"runs_through" msgpack:"runs_through"`
	// Behind holds each data channel that was written without its index and whose
	// values Sift has not confirmed.
	Behind []ChannelPosition `json:"behind" msgpack:"behind"`
}
