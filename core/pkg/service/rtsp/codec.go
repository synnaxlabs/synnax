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
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/pion/rtp"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// unitKind says what a NAL unit holds.
type unitKind uint8

const (
	unitOther unitKind = iota
	// unitDelimiter marks the start of a frame. No decoder needs it.
	unitDelimiter
	// unitParameters holds settings that a decoder needs before a keyframe.
	unitParameters
	// unitPicture holds a part of a frame that needs an earlier frame.
	unitPicture
	// unitKeyPicture holds a part of a keyframe.
	unitKeyPicture
)

// codec is what the assembler needs to know about one video codec.
type codec struct {
	id telem.VideoCodec
	// kind returns the kind of unit, and its position among the parameter sets when it
	// is one.
	kind func(unit []byte) (unitKind, int)
	// firstOffset is the offset of the byte whose top bit is set in the unit that
	// starts a frame.
	firstOffset int
	// parameters holds the parameter sets that the camera describes its stream with,
	// in the order that a decoder reads them. A set that it leaves out is empty.
	parameters [][]byte
	// newDecoder returns a function that adds a packet to a frame. It returns the NAL
	// units of a frame and its RTP timestamp with the packet that ends the frame.
	newDecoder func() (decodeFunc, error)
}

type decodeFunc func(*rtp.Packet) ([][]byte, uint32, error)

// h264Kind follows Table 7-1 of ITU-T H.264. A recovery point is not a keyframe,
// because a browser starts to decode only at an IDR picture.
func h264Kind(unit []byte) (unitKind, int) {
	switch unit[0] & 0x1F {
	case 1, 2, 3, 4:
		return unitPicture, 0
	case 5:
		return unitKeyPicture, 0
	case 7:
		return unitParameters, 0
	case 8:
		return unitParameters, 1
	case 9:
		return unitDelimiter, 0
	default:
		return unitOther, 0
	}
}

// h265Kind follows Table 7-1 of ITU-T H.265.
func h265Kind(unit []byte) (unitKind, int) {
	switch t := unit[0] >> 1 & 0x3F; {
	case t < 16:
		return unitPicture, 0
	case t < 22:
		return unitKeyPicture, 0
	case t >= 32 && t < 35:
		return unitParameters, int(t - 32)
	case t == 35:
		return unitDelimiter, 0
	default:
		return unitOther, 0
	}
}

// errNoVideo is the error of a stream with no video that a channel can hold.
var errNoVideo = errors.New("the stream has no H.264 or H.265 video")

// findVideo returns the H.264 or H.265 stream of a camera and its codec. It returns
// errNoVideo when desc holds neither.
func findVideo(
	desc *description.Session,
) (*description.Media, format.Format, codec, error) {
	var h264 *format.H264
	if media := desc.FindFormat(&h264); media != nil {
		return media, h264, codec{
			id:          telem.VideoCodecH264,
			kind:        h264Kind,
			firstOffset: 1,
			parameters:  [][]byte{h264.SPS, h264.PPS},
			newDecoder: func() (decodeFunc, error) {
				d, err := h264.CreateDecoder()
				if err != nil {
					return nil, err
				}
				return d.Decode2, nil
			},
		}, nil
	}
	var h265 *format.H265
	if media := desc.FindFormat(&h265); media != nil {
		return media, h265, codec{
			id:          telem.VideoCodecH265,
			kind:        h265Kind,
			firstOffset: 2,
			parameters:  [][]byte{h265.VPS, h265.SPS, h265.PPS},
			newDecoder: func() (decodeFunc, error) {
				d, err := h265.CreateDecoder()
				if err != nil {
					return nil, err
				}
				return d.Decode2, nil
			},
		}, nil
	}
	return nil, nil, codec{}, errNoVideo
}
