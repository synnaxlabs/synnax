// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package relay

import (
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/units"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// Request opens or updates a relay subscription, streaming live samples for the given
// channels. Sending a new Request replaces the previous set of channels.
type Request struct {
	// Keys are the channels to stream live samples from.
	Keys channel.Keys
	// UntimedKeys are the keys among Keys whose samples the streamer needs with no
	// time. A frame holds the time series of a clock only beside a series of a key
	// outside them that names the clock.
	UntimedKeys channel.Keys
	// DataTypes holds the data type of each of Keys, in order, when a transport encodes
	// the responses. The streamer only passes them on in the KeyUpdate.
	DataTypes []telem.DataType
	// Units names the unit that the streamer sends each channel of Keys in. A channel
	// that it does not name keeps its unit from before the request, and a new one comes
	// in the unit that it has now.
	Units units.Selection
	// AckRequested asks the streamer for a Response with Ack set once the relay applies
	// Keys. A write issued after the ack is delivered.
	AckRequested bool
}

// Response carries a batch of live samples delivered to a relay subscriber.
type Response struct {
	// Frame holds the live samples for the subscribed channels.
	Frame frame.Frame `json:"frame"`
	// Group identifies the control group that produced the frame, used to filter
	// relayed frames (see relay ExcludeGroups).
	Group uint32 `json:"group"`
	// Repeats holds the clocks whose series in Frame repeat stamps that the writer of
	// the clock streams in a frame of its own: the clocks of a writer of data alone,
	// and of a calculation. A streamer keeps the series of such a clock only beside a
	// series that it keeps, of another channel, that names the clock. It never leaves
	// the Core.
	Repeats channel.Keys `json:"-"`
	// Aligned marks a frame of a calculation session. A streamer passes the mark on, so
	// a layer that joins responses can keep these frames apart. It never leaves the
	// Core.
	Aligned bool `json:"-"`
	// KeepAlive marks an empty response emitted on the wire so the client can detect a
	// silently dead connection. The relay never sets it; the API layer's response
	// sender does.
	KeepAlive bool `json:"keep_alive"`
	// Ack marks the empty response that answers a Request with AckRequested set. Acks
	// arrive in the order of their requests.
	Ack bool `json:"ack"`
	// Units holds the units of the streamer in the answer to an open and in an ack. A
	// streamer that opens with them sends the same numbers.
	Units units.Selection `json:"units,omitzero"`
	// Missed marks an empty response that a streamer opened with MissedRequested
	// sends after the relay drops frames for it. The marker follows every frame
	// buffered before the drops. Changes in the dropped frames never arrive, so a
	// consumer that holds state from the stream must read it again. The API layer also
	// sends one when the subject's access changes, and maps every record channel to the
	// zero range.
	Missed bool `json:"missed"`
	// MissedRanges maps each channel with samples in the frames that a missed marker
	// reports to the time range of those samples. A channel whose dropped samples carry
	// no time range, such as a virtual channel, maps to the zero range.
	MissedRanges map[channel.Key]telem.TimeRange `json:"missed_ranges,omitempty"`
	// Applied is the total of the requests from the inlet that the streamer applied
	// before this response. The open request is not one of them, since it reaches the
	// streamer through its config. The frames from this response on pass the keys of
	// the last request that the total counts. A layer that drops or merges a response
	// carries nothing. A response that a layer above the relay adds holds zero. It
	// never leaves the Core.
	Applied int `json:"-"`
	// KeyUpdate holds what the requests that Applied counts did to the keys. It is nil
	// when Applied is zero. It never leaves the Core.
	KeyUpdate *KeyUpdate `json:"-"`
	// owed holds the clocks whose time series in Frame a streamer keeps although no
	// series of Frame names them. The relay sets it for each streamer.
	owed channel.Keys
	// accepted holds the channels of the streamer when the relay buffered the response.
	accepted *keySets
}

// KeyUpdate is what the requests to a streamer since its open did to its keys. It holds
// only the last keys, so an update that no response carries leaves nothing behind. Do
// not change it, since several responses share it.
type KeyUpdate struct {
	// Since maps each channel of the last request to the total of the requests when the
	// streamer last got the channel. Zero is the open.
	Since map[channel.Key]int
	// Named is the number of the requests that name keys.
	Named int
	// Keys are the keys of the last request that names keys.
	Keys channel.Keys
	// DataTypes are the DataTypes of that request.
	DataTypes []telem.DataType
}

// next returns the update that also counts req, which makes the total applied. held
// holds the channels of the streamer before req.
func (u *KeyUpdate) next(
	req Request,
	held set.Set[channel.Key],
	applied int,
) *KeyUpdate {
	var n KeyUpdate
	if u != nil {
		n = *u
	}
	since := make(map[channel.Key]int, len(req.Keys))
	for _, key := range req.Keys {
		if held.Contains(key) {
			since[key] = n.Since[key]
		} else {
			since[key] = applied
		}
	}
	n.Since = since
	if len(req.Keys) > 0 {
		n.Named++
		n.Keys, n.DataTypes = req.Keys, req.DataTypes
	}
	return &n
}
