// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package rtsp

import (
	"github.com/bluenviron/gortsplib/v5/pkg/format/rtph264"
	"github.com/bluenviron/gortsplib/v5/pkg/format/rtph265"
	"github.com/pion/rtp"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

const (
	// maxReorder is the longest step back, in the 90 kHz RTP clock of video, that a
	// B-frame makes. A longer one is a camera that reset its clock.
	maxReorder = 90_000
	// maxStepsBack is how many frames of one group may step back in time before the
	// stream counts as one with B-frames, so that one clock correction does not.
	maxStepsBack = 1
)

// errBFrames is the error of a stream whose frames do not arrive in the order that they
// show in.
var errBFrames = errors.New("the stream has B-frames")

// result is what the assembler makes of one packet. The zero value is a packet that
// ends no frame.
type result struct {
	// skipped says why the task skipped a frame. Empty when it skipped none.
	skipped string
	// sample is a whole frame as a sample of a video channel, or nil.
	sample   []byte
	keyframe bool
	// arrived is the time that the last packet of sample came, after the time of the
	// frame before it.
	arrived telem.TimeStamp
}

// assembler turns the RTP packets of one connection into whole frames. A decoder gives
// no error for a missing piece, so after a loss the assembler skips every frame up to
// the next keyframe.
type assembler struct {
	decode decodeFunc
	codec  codec
	// parameters holds the last parameter sets of each kind.
	parameters [][][]byte
	// next is the sequence number after that of the last packet.
	next uint16
	// last is the RTP timestamp of the last frame.
	last uint32
	// stepsBack counts the frames since the last keyframe that are earlier than the
	// frame before them.
	stepsBack int
	// received is true once a packet arrives, and timed once a frame does.
	received, timed bool
	// synced is true while each frame decodes from the ones before it.
	synced bool
	// lost is true from a loss until the next keyframe. It is false before the first
	// keyframe of a connection, since a stream may start between two.
	lost bool
	// skipped says why the frame in progress, or one before it, is lost. It is empty
	// when none is.
	skipped string
}

func newAssembler(c codec) (*assembler, error) {
	decode, err := c.newDecoder()
	if err != nil {
		return nil, err
	}
	a := &assembler{
		codec:      c,
		decode:     decode,
		parameters: make([][][]byte, len(c.parameters)),
	}
	for i, p := range c.parameters {
		if len(p) > 0 {
			a.parameters[i] = [][]byte{p}
		}
	}
	return a, nil
}

const (
	lostReason = "The camera left out a part of the stream. The task waits for the " +
		"next keyframe. Check the network and the load of the camera."
	unreadableReason = "The camera sent a part of the stream that does not follow the " +
		"format. The task waits for the next keyframe."
	noParametersReason = "The camera sent a keyframe without the settings that a " +
		"decoder needs."
)

// push adds a packet. It returns errBFrames when the stream has B-frames.
func (a *assembler) push(pkt *rtp.Packet) (result, error) {
	if a.received && pkt.SequenceNumber != a.next {
		if err := a.reset(lostReason); err != nil {
			return result{}, err
		}
	}
	a.received, a.next = true, pkt.SequenceNumber+1
	if len(pkt.Payload) == 0 {
		return result{}, nil
	}
	units, ts, err := a.decode(pkt)
	if errors.IsAny(
		err, rtph264.ErrMorePacketsNeeded, rtph265.ErrMorePacketsNeeded,
	) {
		return result{}, nil
	}
	var res result
	if err != nil {
		if err := a.reset(unreadableReason); err != nil {
			return result{}, err
		}
		// Each packet left of a broken frame fails. The marker is on the last one.
		if !pkt.Marker {
			return result{}, nil
		}
	} else if res, err = a.frame(units, ts); err != nil {
		return result{}, err
	}
	res.skipped, a.skipped = a.skipped, ""
	return res, nil
}

// reset drops the frame in progress, which misses a part because of reason. The decoder
// holds the other parts, and would return them as a whole frame.
func (a *assembler) reset(reason string) error {
	decode, err := a.codec.newDecoder()
	if err != nil {
		return err
	}
	a.decode = decode
	a.lose(reason)
	return nil
}

// lose waits for the next keyframe because of reason. A connection that has had no
// keyframe has nothing to lose.
func (a *assembler) lose(reason string) {
	a.lost = a.lost || a.synced
	a.synced = false
	if a.lost && a.skipped == "" {
		a.skipped = reason
	}
}

// frame returns the sample of units, the NAL units of one frame with the timestamp ts.
func (a *assembler) frame(units [][]byte, ts uint32) (result, error) {
	var (
		sets         = make([][][]byte, len(a.parameters))
		first        []byte
		picture, key bool
	)
	for _, u := range units {
		kind, i := a.codec.kind(u)
		if kind == unitParameters {
			sets[i] = append(sets[i], u)
		}
		if kind != unitPicture && kind != unitKeyPicture {
			continue
		}
		if !picture {
			first = u
		}
		picture, key = true, key || kind == unitKeyPicture
	}
	for i, s := range sets {
		if len(s) > 0 {
			a.parameters[i] = s
		}
	}
	if !picture {
		return result{}, nil
	}
	if key {
		a.stepsBack = 0
	}
	if step := int32(ts - a.last); a.timed && step < 0 && step > -maxReorder {
		if a.stepsBack++; a.stepsBack > maxStepsBack {
			return result{}, errBFrames
		}
	}
	a.last, a.timed = ts, true
	if at := a.codec.firstOffset; len(first) <= at || first[at]&0x80 == 0 {
		a.lose(lostReason)
		return result{}, nil
	}
	if !key {
		if !a.synced {
			a.lose(lostReason)
			return result{}, nil
		}
		return result{sample: a.sample(units, false)}, nil
	}
	for _, s := range a.parameters {
		if len(s) == 0 {
			a.synced, a.lost, a.skipped = false, true, noParametersReason
			return result{}, nil
		}
	}
	a.synced, a.lost = true, false
	return result{sample: a.sample(units, true), keyframe: true}, nil
}

// sample returns units as a sample of a video channel. That of a keyframe starts with
// the parameter sets, also when the camera sends them only in its description.
func (a *assembler) sample(units [][]byte, key bool) []byte {
	var kept [][]byte
	if key {
		for _, s := range a.parameters {
			kept = append(kept, s...)
		}
	}
	for _, u := range units {
		kind, _ := a.codec.kind(u)
		if kind == unitDelimiter || key && kind == unitParameters {
			continue
		}
		kept = append(kept, u)
	}
	size := 0
	for _, u := range kept {
		size += len(startCode) + len(u)
	}
	data := make([]byte, 0, size)
	for _, u := range kept {
		data = append(append(data, startCode...), u...)
	}
	return telem.EncodeVideoSample(telem.VideoSample{
		Data: data, Codec: a.codec.id, Keyframe: key,
	})
}

// startCode comes before each NAL unit of an Annex B stream.
const startCode = "\x00\x00\x00\x01"
