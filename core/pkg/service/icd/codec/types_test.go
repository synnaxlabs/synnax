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
	"github.com/synnaxlabs/synnax/pkg/service/icd/codec"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Types", func() {
	Describe("ChannelTypes", func() {
		It("Should hold one type or more for each kind of field", func() {
			kinds := make([]payload.Kind, 0, len(codec.ChannelTypes()))
			for _, dt := range codec.ChannelTypes() {
				kinds = append(kinds, MustBeOK(payload.KindOf(dt)))
			}
			Expect(kinds).To(ContainElements(
				payload.KindFloat,
				payload.KindInteger,
				payload.KindUnsigned,
				payload.KindBoolean,
				payload.KindTimestamp,
				payload.KindUUID,
				payload.KindString,
				payload.KindJSON,
				payload.KindBytes,
			))
		})
	})

	DescribeTable(
		"DefaultType",
		func(k payload.Kind, scaled bool, expected telem.DataType) {
			Expect(codec.DefaultType(k, scaled)).To(Equal(expected))
			Expect(codec.Converts(k, expected, scaled)).To(BeTrue())
			Expect(codec.Encodes(k, expected, scaled)).To(BeTrue())
		},
		Entry("a float", payload.KindFloat, false, telem.Float64T),
		Entry("an integer", payload.KindInteger, false, telem.Int64T),
		Entry("an unsigned integer", payload.KindUnsigned, false, telem.Uint64T),
		Entry("a boolean", payload.KindBoolean, false, telem.Uint8T),
		Entry("a timestamp", payload.KindTimestamp, false, telem.TimestampT),
		Entry("a UUID", payload.KindUUID, false, telem.UUIDT),
		Entry("text", payload.KindString, false, telem.StringT),
		Entry("JSON", payload.KindJSON, false, telem.JSONT),
		Entry("bytes", payload.KindBytes, false, telem.BytesT),
		Entry("a scaled integer", payload.KindInteger, true, telem.Float64T),
	)

	It("Should panic on the default type of a kind that does not exist", func() {
		Expect(func() { codec.DefaultType("shape", false) }).
			To(PanicWith(MatchError(ContainSubstring("unknown kind shape"))))
	})

	DescribeTable(
		"Encodes",
		func(k payload.Kind, dt telem.DataType, scaled, encodes bool) {
			Expect(codec.Encodes(k, dt, scaled)).To(Equal(encodes))
		},
		Entry(
			"a float to an integer",
			payload.KindInteger,
			telem.Float64T,
			false,
			true,
		),
		Entry(
			"an integer to a boolean",
			payload.KindBoolean,
			telem.Uint8T,
			false,
			true,
		),
		Entry("text to a number", payload.KindFloat, telem.StringT, false, false),
		Entry("text to text", payload.KindString, telem.StringT, false, true),
		Entry(
			"a float to a scaled field",
			payload.KindInteger,
			telem.Float32T,
			true,
			true,
		),
		Entry("an integer to a scaled field",
			payload.KindInteger, telem.Int64T, true, false),
	)
})
