// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package telem

import (
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

const (
	// videoHeaderSize is the size of the header of a video sample: the flags, then the
	// codec.
	videoHeaderSize = 2
	// videoKeyframeFlag is set in the flags of a keyframe. The other bits are 0.
	videoKeyframeFlag = 1 << 0
)

// VideoSample is one frame of encoded video, the content of a sample of VideoT.
type VideoSample struct {
	// Data is one access unit in Annex B form. That of a keyframe starts with the
	// parameter sets that a decoder needs.
	Data []byte
	// Codec is the codec of Data.
	Codec VideoCodec
	// Keyframe is true when the frame decodes without an earlier frame.
	Keyframe bool
}

// IsKeyframe returns true if sample, a sample of dt, depends on no sample before it,
// which holds for each sample of a type without keyframes. It reads only the first byte
// of sample, so a caller can pass a prefix.
func IsKeyframe(dt DataType, sample []byte) bool {
	return !dt.HasKeyframes() ||
		len(sample) > 0 && sample[0]&videoKeyframeFlag != 0
}

// EncodeVideoSample returns the sample of VideoT that holds the frame v.
func EncodeVideoSample(v VideoSample) []byte {
	sample := make([]byte, videoHeaderSize, videoHeaderSize+len(v.Data))
	if v.Keyframe {
		sample[0] = videoKeyframeFlag
	}
	sample[1] = byte(v.Codec)
	return append(sample, v.Data...)
}

// DecodeVideoSample returns the frame in sample, one sample of VideoT. The data of the
// frame aliases sample. It returns an error wrapping validate.ErrValidation when sample
// is shorter than its header, sets an unknown flag, or names an unknown codec.
func DecodeVideoSample(sample []byte) (VideoSample, error) {
	if len(sample) < videoHeaderSize {
		return VideoSample{}, errors.Wrapf(
			validate.ErrValidation,
			"a video sample starts with a %d-byte header, but this one has %d bytes",
			videoHeaderSize, len(sample),
		)
	}
	if sample[0]&^videoKeyframeFlag != 0 {
		return VideoSample{}, errors.Wrapf(
			validate.ErrValidation, "a video sample has unknown flags %#02x", sample[0],
		)
	}
	codec := VideoCodec(sample[1])
	if !codec.IsValid() {
		return VideoSample{}, errors.Wrapf(
			validate.ErrValidation, "a video sample has unknown codec %d", sample[1],
		)
	}
	return VideoSample{
		Data:     sample[videoHeaderSize:],
		Codec:    codec,
		Keyframe: sample[0]&videoKeyframeFlag != 0,
	}, nil
}
