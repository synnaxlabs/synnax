// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package codec_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Many declared clocks", func() {
	// Two keys run on each clock.
	const (
		keys   = 140
		clocks = 70
	)
	// clockedHalf returns a frame of the data where only the keys on the upper half of
	// the clocks keep their clock.
	clockedHalf := func() framer.Frame {
		var (
			ks     = make(channel.Keys, 0, keys)
			series = make([]telem.Series, 0, keys)
		)
		for i := range keys {
			s := telem.NewSeries(make([]float32, 1))
			if i%clocks >= clocks/2 {
				s.Clock = uint32(keys + 1 + i%clocks)
			}
			ks, series = append(ks, channel.Key(i+1)), append(series, s)
		}
		return frame.NewMulti(ks, series)
	}

	It("Should keep each declared clock that an agreed clock names", func(
		ctx SpecContext,
	) {
		enc, first, data := declaredShape(keys, clocks)
		dec, _, _ := declaredShape(keys, clocks)
		roundTrip := func(fr framer.Frame) []byte {
			GinkgoHelper()
			encoded := MustSucceed(enc.Encode(ctx, fr))
			Expect(MustSucceed(dec.Decode(encoded)).Frame).To(MatchFrame(fr.Frame))
			return encoded
		}
		roundTrip(first)
		steady := roundTrip(data)
		Expect(steady[0] & 0x80).To(BeZero())
		Expect(roundTrip(data)).To(Equal(steady))
	})

	It("Should drop each declared clock that no agreed clock names", func(
		ctx SpecContext,
	) {
		enc, first, _ := declaredShape(keys, clocks)
		dec, _, _ := declaredShape(keys, clocks)
		roundTrip := func(fr framer.Frame) []byte {
			GinkgoHelper()
			encoded := MustSucceed(enc.Encode(ctx, fr))
			Expect(MustSucceed(dec.Decode(encoded)).Frame).To(MatchFrame(fr.Frame))
			return encoded
		}
		roundTrip(first)
		moved := roundTrip(clockedHalf())
		Expect(moved[5] & 0b0000_1000).NotTo(BeZero())
		steady := roundTrip(clockedHalf())
		Expect(steady[0] & 0x80).To(BeZero())
		// The extension flags, the list of the clocks kept, and a clock override of
		// each key that left its clock.
		Expect(len(moved) - len(steady)).To(Equal(1 + 4 + 4*clocks/2 + 4 + 9*keys/2))
	})
})
