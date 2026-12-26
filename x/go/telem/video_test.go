// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package telem_test

import (
	"encoding/hex"
	"encoding/json/v2"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// videoVectors are the frames that every language encodes and decodes.
type videoVectors struct {
	Frames []struct {
		Name     string           `json:"name"`
		Codec    telem.VideoCodec `json:"codec"`
		Keyframe bool             `json:"keyframe"`
		Data     string           `json:"data"`
		Sample   string           `json:"sample"`
	} `json:"frames"`
	Invalid []struct {
		Name   string `json:"name"`
		Sample string `json:"sample"`
		Error  string `json:"error"`
	} `json:"invalid"`
}

var _ = Describe("IsKeyframe", func() {
	DescribeTable("Should tell a sample that depends on no other",
		func(dt telem.DataType, sample []byte, keyframe bool) {
			Expect(telem.IsKeyframe(dt, sample)).To(Equal(keyframe))
		},
		Entry("a keyframe of video", telem.VideoT, telem.EncodeVideoSample(
			telem.VideoSample{Codec: telem.VideoCodecH264, Keyframe: true},
		), true),
		Entry("the first byte of a keyframe", telem.VideoT, []byte{1}, true),
		Entry("another frame of video", telem.VideoT, telem.EncodeVideoSample(
			telem.VideoSample{Codec: telem.VideoCodecH265, Data: []byte{1}},
		), false),
		Entry("an empty sample of video", telem.VideoT, nil, false),
		Entry("a sample of text", telem.StringT, []byte{0}, true),
		Entry("an empty sample of text", telem.StringT, nil, true),
		Entry("a number", telem.Uint8T, []byte{0}, true),
	)
})

var _ = Describe("VideoSample", func() {
	var vectors videoVectors
	file := MustSucceed(os.ReadFile("../../testdata/telem/video_sample.json"))
	Expect(json.Unmarshal(file, &vectors)).To(Succeed())
	Expect(vectors.Frames).ToNot(BeEmpty())
	Expect(vectors.Invalid).ToNot(BeEmpty())

	for _, v := range vectors.Frames {
		It("Should encode "+v.Name, func() {
			Expect(telem.EncodeVideoSample(telem.VideoSample{
				Data:     MustSucceed(hex.DecodeString(v.Data)),
				Codec:    v.Codec,
				Keyframe: v.Keyframe,
			})).To(Equal(MustSucceed(hex.DecodeString(v.Sample))))
		})

		It("Should decode "+v.Name, func() {
			sample := MustSucceed(hex.DecodeString(v.Sample))
			Expect(telem.DecodeVideoSample(sample)).To(Equal(telem.VideoSample{
				Data:     MustSucceed(hex.DecodeString(v.Data)),
				Codec:    v.Codec,
				Keyframe: v.Keyframe,
			}))
		})
	}

	for _, v := range vectors.Invalid {
		It("Should refuse to decode "+v.Name, func() {
			sample := MustSucceed(hex.DecodeString(v.Sample))
			Expect(telem.DecodeVideoSample(sample)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(v.Error)),
			))
		})
	}

	It("Should refuse a sample with an unknown flag", func() {
		Expect(telem.DecodeVideoSample([]byte{0b11, 1, 0})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("unknown flags 0x03")),
		))
	})
})
