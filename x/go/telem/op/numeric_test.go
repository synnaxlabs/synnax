// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package op_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/telem/op"
	. "github.com/synnaxlabs/x/testutil"
)

var numeric = op.Numeric[string]{
	F64: "f64", F32: "f32", I64: "i64", I32: "i32", I16: "i16", I8: "i8",
	U64: "u64", U32: "u32", U16: "u16", U8: "u8",
}

var _ = Describe("Numeric", func() {
	DescribeTable("Should return the operation of each numeric data type",
		func(dt telem.DataType, expected string) {
			Expect(MustBeOk(numeric.For(dt))).To(Equal(expected))
		},
		Entry("float64", telem.Float64T, "f64"),
		Entry("float32", telem.Float32T, "f32"),
		Entry("int64", telem.Int64T, "i64"),
		Entry("timestamp", telem.TimestampT, "i64"),
		Entry("int32", telem.Int32T, "i32"),
		Entry("int16", telem.Int16T, "i16"),
		Entry("int8", telem.Int8T, "i8"),
		Entry("uint64", telem.Uint64T, "u64"),
		Entry("uint32", telem.Uint32T, "u32"),
		Entry("uint16", telem.Uint16T, "u16"),
		Entry("uint8", telem.Uint8T, "u8"),
	)
	DescribeTable("Should return false for a data type that is not numeric",
		func(dt telem.DataType) {
			_, ok := numeric.For(dt)
			Expect(ok).To(BeFalse())
		},
		Entry("uuid", telem.UUIDT),
		Entry("string", telem.StringT),
		Entry("bytes", telem.BytesT),
		Entry("json", telem.JSONT),
		Entry("boolean", telem.BooleanT),
		Entry("video", telem.VideoT),
		Entry("unknown", telem.DataType("custom")),
	)
})
