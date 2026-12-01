// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package pb_test

import (
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave/pb"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Translator", func() {
	base := slave.StartupParameterBase{Index: 0x8000, SubIndex: 2, Name: "Gain"}

	DescribeTable(
		"Should round trip a startup parameter",
		func(v slave.StartupParameterVariant) {
			p := slave.StartupParameter{Variant: v}
			translated := MustSucceed(pb.StartupParameterToPB(p))
			Expect(pb.StartupParameterFromPB(translated)).To(Equal(p))
		},
		Entry("of a negative int8", slave.Int8StartupParameter{
			StartupParameterBase: base,
			Value:                -5,
		}),
		Entry("of the largest uint16", slave.Uint16StartupParameter{
			StartupParameterBase: base,
			Value:                math.MaxUint16,
		}),
		Entry("of a float64", slave.Float64StartupParameter{
			StartupParameterBase: base,
			Value:                1.5,
		}),
	)

	It("Should reject an int8 startup parameter out of range", func() {
		Expect(pb.StartupParameterFromPB(&pb.StartupParameter{
			Variant: &pb.StartupParameter_Int8{
				Int8: &pb.StartupParameterInt8Payload{Value: 200},
			},
		})).Error().To(MatchError(ContainSubstring("200 is out of range")))
	})

	It("Should round trip a read binding", func() {
		b := slave.ReadBinding{
			Index:    0x6000,
			SubIndex: 1,
			Samples:  slave.SamplesCalibrated,
			Channel:  channel.Key(12),
		}
		Expect(pb.ReadBindingFromPB(MustSucceed(pb.ReadBindingToPB(b)))).To(Equal(b))
	})

	It("Should reject a read binding with unspecified samples", func() {
		Expect(pb.ReadBindingFromPB(&pb.ReadBinding{
			Samples: pb.Samples_SAMPLES_UNSPECIFIED,
		})).Error().To(MatchError(ContainSubstring("unrecognized Samples value")))
	})

	It("Should round trip a write binding with a state channel", func() {
		b := slave.WriteBinding{
			Index:    0x7000,
			SubIndex: 1,
			Command:  channel.Key(12),
			State:    new(channel.Key(13)),
		}
		Expect(pb.WriteBindingFromPB(MustSucceed(pb.WriteBindingToPB(b)))).To(Equal(b))
	})
})
